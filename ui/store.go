// Package ui provides AsterNous's Pure-Go MyGo v1.0.0-beta.4 frontend module,
// reusing github.com/LLLin000/AsterUI/agent and DeepSeek-Harness-inspired
// chat, trajectory, inline approval diff, and 5-section settings flows.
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
	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
)

// SettingsSection identifies one of the 5 DeepSeek-Harness-inspired settings panels.
type SettingsSection int

const (
	SectionModels SettingsSection = iota
	SectionAgentLoop
	SectionKnowledge
	SectionSafety
	SectionTrace
)

// SettingsState holds persisted UI & harness configuration. Raw API keys are
// write-only: once saved they are cleared from draft inputs and never echoed.
type SettingsState struct {
	Dialect        asternous.ModelDialect
	BaseURL        string
	ModelID        string
	FailoverModel  string
	APIKeySet      bool
	APIKeyMasked   string
	SearchProvider string // "exa" | "duckduckgo"
	ExaKeySet      bool
	ExaKeyMasked   string
	EnablePubMed   bool
	EnableLazyMCP  bool

	Effort         agent.EffortLevel
	TranscriptMode agent.TranscriptViewMode
	CollapseTiming agent.CollapseTiming
	FoldedReplies  agent.FoldedReplies
	UsageMode      agent.PerformanceUsageMode

	CompactAfterMsgs int
	MaxToolSteps     int
	MaxSessionTokens int
	ModeLabShield    bool
	AlwaysAskEdit    bool
	MaskSecrets      bool
}

// DefaultSettings returns safe scientific-harness defaults.
func DefaultSettings() SettingsState {
	return SettingsState{
		Dialect:          asternous.DialectOpenAI,
		BaseURL:          "https://api.openai.com/v1",
		ModelID:          "gpt-4o",
		SearchProvider:   "exa",
		EnablePubMed:     true,
		Effort:           agent.EffortMedium,
		TranscriptMode:   agent.TranscriptDetailed,
		CollapseTiming:   agent.CollapseOnCompletion,
		FoldedReplies:    agent.FoldedAll,
		UsageMode:        agent.UsageCompact,
		CompactAfterMsgs: 12,
		MaxToolSteps:     24,
		MaxSessionTokens: 0,
		AlwaysAskEdit:    true,
		MaskSecrets:      true,
	}
}

// TraceSnapshot summarizes session telemetry for SectionTrace.
type TraceSnapshot struct {
	TotalTurns   int
	ToolCalls    int
	ToolErrors   int
	CacheHitRate float64
}

// SettingsDraft holds persistent form draft signals so section navigation,
// connection tests (ConnStatus refresh), or mobile top-right Save never lose
// unsaved user edits.
type SettingsDraft struct {
	Dialect          *ui.Signal[string]
	BaseURL          *ui.Signal[string]
	ModelID          *ui.Signal[string]
	FailoverModel    *ui.Signal[string]
	APIKeySet        *ui.Signal[bool]
	APIKeyDraft      *ui.Signal[string]
	TranscriptMode   *ui.Signal[string]
	CollapseTiming   *ui.Signal[string]
	UsageMode        *ui.Signal[string]
	MaxToolSteps     *ui.Signal[float64]
	CompactAfterMsgs *ui.Signal[float64]
	SearchProvider   *ui.Signal[string]
	EnablePubMed     *ui.Signal[bool]
	EnableLazyMCP    *ui.Signal[bool]
	ExaKeySet        *ui.Signal[bool]
	ExaKeyDraft      *ui.Signal[string]
	ModeLabShield    *ui.Signal[bool]
	AlwaysAskEdit    *ui.Signal[bool]
	MaskSecrets      *ui.Signal[bool]
}

// ChatStore is the headless Signal-backed ViewModel connecting
// control.EventBus and asternous.Session to asterui/agent views.
type ChatStore struct {
	mu            sync.Mutex
	turns         map[string]*agent.TurnModel
	turnOrd       []string
	sceneCards    map[string]*vizui.SceneCardState
	draftCards    map[string]*DraftWidgetCardState
	settingsDraft *SettingsDraft
	nextSeq       int
	apiKey        string
	exaKey        string

	Turns            *ui.Signal[[]*agent.TurnModel]
	Input            *ui.Signal[string]
	Streaming        *ui.Signal[bool]
	Effort           *ui.Signal[agent.EffortLevel]
	Usage            *ui.Signal[agent.UsageSnapshot]
	Settings         *ui.Signal[SettingsState]
	Trace            *ui.Signal[TraceSnapshot]
	ActiveTab        *ui.Signal[int] // 0 = Chat, 1 = Settings
	MobilePreview    *ui.Signal[bool]
	DebugMode        *ui.Signal[bool]
	SettingsPage     *ui.Signal[SettingsSection]
	MobileInDetail   *ui.Signal[bool]
	Sessions         *ui.Signal[[]SessionMeta]
	ActiveSessionID  *ui.Signal[string]
	Ledger           *ui.Signal[[]asternous.WorkspaceEntry]
	LedgerExpanded   *ui.Signal[bool]
	Attachments      *ui.Signal[[]PendingAttachment]
	AttachmentChips  *ui.Signal[[]agent.AttachmentChip]
	SelectedModel        *ui.Signal[string]
	ModelPickerOpen      *ui.Signal[bool]
	AdvancedSettingsOpen *ui.Signal[bool]
	ConnStatus           *ui.Signal[string]
	ConnLatencyMs    *ui.Signal[int64]
	ConnError        *ui.Signal[string]
	OnInsertAsterML  func(string)
	OnTestConnection func(SettingsState)
	// OnPatchScene fires when a scene-card stepper patches an input locally;
	// LiveController wires it to Session.PatchScene (persist + broadcast)
	// and returns the updated authoritative snapshot JSON (or error).
	OnPatchScene        func(sceneID, inputID string, value float64) (string, error)
	OnPatchSceneState   func(sceneID, stateID string, value any) (string, error)
	OnMutateScene       func(sceneID, snapshotJSON string) error
	OnUpsertLedger      func(asternous.WorkspaceEntry) error
	OnPatchDraftWidget  func(draftID string, patch map[string]any) (*asternous.DraftWidget, error)
	OnCommitDraftWidget func(draftID string) (asternous.ACIResponse, error)
}

// NewChatStore creates a reactive ChatStore ready for headless tests or MyGo rendering.
func NewChatStore() *ChatStore {
	def := DefaultSettings()
	return &ChatStore{
		turns:           make(map[string]*agent.TurnModel),
		sceneCards:      make(map[string]*vizui.SceneCardState),
		draftCards:      make(map[string]*DraftWidgetCardState),
		Turns:           ui.NewSignalFunc[[]*agent.TurnModel](nil, nil),
		Input:           ui.NewSignal(""),
		Streaming:       ui.NewSignal(false),
		Effort:          ui.NewSignal(def.Effort),
		Usage:           ui.NewSignal(agent.UsageSnapshot{MaxToolSteps: def.MaxToolSteps}),
		Settings:        ui.NewSignal(def),
		Trace:           ui.NewSignal(TraceSnapshot{}),
		ActiveTab:       ui.NewSignal(0),
		MobilePreview:   ui.NewSignal(false),
		DebugMode:       ui.NewSignal(false),
		SettingsPage:    ui.NewSignal(SectionModels),
		MobileInDetail:  ui.NewSignal(false),
		Sessions:        ui.NewSignalFunc[[]SessionMeta](nil, nil),
		ActiveSessionID: ui.NewSignal("default"),
		Ledger:          ui.NewSignalFunc[[]asternous.WorkspaceEntry](nil, nil),
		LedgerExpanded:  ui.NewSignal(false),
		Attachments:     ui.NewSignalFunc[[]PendingAttachment](nil, nil),
		AttachmentChips: ui.NewSignalFunc[[]agent.AttachmentChip](nil, nil),
		SelectedModel:        ui.NewSignal(def.ModelID),
		ModelPickerOpen:      ui.NewSignal(false),
		AdvancedSettingsOpen: ui.NewSignal(false),
		ConnStatus:           ui.NewSignal(""),
		ConnLatencyMs:   ui.NewSignal[int64](0),
		ConnError:       ui.NewSignal(""),
	}
}

// EnsureSettingsDraft returns the persistent draft signals for RenderSettings,
// lazily initializing them from the current committed SettingsState.
func (s *ChatStore) EnsureSettingsDraft() *SettingsDraft {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settingsDraft != nil {
		return s.settingsDraft
	}
	st := s.Settings.Peek()
	s.settingsDraft = &SettingsDraft{
		Dialect:          ui.NewSignal(string(st.Dialect)),
		BaseURL:          ui.NewSignal(st.BaseURL),
		ModelID:          ui.NewSignal(st.ModelID),
		FailoverModel:    ui.NewSignal(st.FailoverModel),
		APIKeySet:        ui.NewSignal(st.APIKeySet),
		APIKeyDraft:      ui.NewSignal(""),
		TranscriptMode:   ui.NewSignal(string(st.TranscriptMode)),
		CollapseTiming:   ui.NewSignal(string(st.CollapseTiming)),
		UsageMode:        ui.NewSignal(string(st.UsageMode)),
		MaxToolSteps:     ui.NewSignal(float64(st.MaxToolSteps)),
		CompactAfterMsgs: ui.NewSignal(float64(st.CompactAfterMsgs)),
		SearchProvider:   ui.NewSignal(st.SearchProvider),
		EnablePubMed:     ui.NewSignal(st.EnablePubMed),
		EnableLazyMCP:    ui.NewSignal(st.EnableLazyMCP),
		ExaKeySet:        ui.NewSignal(st.ExaKeySet),
		ExaKeyDraft:      ui.NewSignal(""),
		ModeLabShield:    ui.NewSignal(st.ModeLabShield),
		AlwaysAskEdit:    ui.NewSignal(st.AlwaysAskEdit),
		MaskSecrets:      ui.NewSignal(st.MaskSecrets),
	}
	return s.settingsDraft
}

// ResetSettingsDraft discards unsaved draft edits and reloads from Settings.
func (s *ChatStore) ResetSettingsDraft() {
	d := s.EnsureSettingsDraft()
	st := s.Settings.Peek()
	d.Dialect.Set(string(st.Dialect))
	d.BaseURL.Set(st.BaseURL)
	d.ModelID.Set(st.ModelID)
	d.FailoverModel.Set(st.FailoverModel)
	d.APIKeySet.Set(st.APIKeySet)
	d.APIKeyDraft.Set("")
	d.TranscriptMode.Set(string(st.TranscriptMode))
	d.CollapseTiming.Set(string(st.CollapseTiming))
	d.UsageMode.Set(string(st.UsageMode))
	d.MaxToolSteps.Set(float64(st.MaxToolSteps))
	d.CompactAfterMsgs.Set(float64(st.CompactAfterMsgs))
	d.SearchProvider.Set(st.SearchProvider)
	d.EnablePubMed.Set(st.EnablePubMed)
	d.EnableLazyMCP.Set(st.EnableLazyMCP)
	d.ExaKeySet.Set(st.ExaKeySet)
	d.ExaKeyDraft.Set("")
	d.ModeLabShield.Set(st.ModeLabShield)
	d.AlwaysAskEdit.Set(st.AlwaysAskEdit)
	d.MaskSecrets.Set(st.MaskSecrets)
}

// CommitSettingsDraft flushes all persistent settings draft signals into Settings
// and returns the committed SettingsState.
func (s *ChatStore) CommitSettingsDraft() SettingsState {
	d := s.EnsureSettingsDraft()
	if rawKey := strings.TrimSpace(d.APIKeyDraft.Peek()); rawKey != "" {
		s.SetAPIKey(rawKey)
		d.APIKeyDraft.Set("")
	}
	if rawExa := strings.TrimSpace(d.ExaKeyDraft.Peek()); rawExa != "" {
		s.SetExaKey(rawExa)
		d.ExaKeyDraft.Set("")
	}
	next := s.Settings.Peek()
	next.Dialect = asternous.ModelDialect(d.Dialect.Peek())
	next.BaseURL = d.BaseURL.Peek()
	next.ModelID = d.ModelID.Peek()
	next.FailoverModel = d.FailoverModel.Peek()
	next.TranscriptMode = agent.TranscriptViewMode(d.TranscriptMode.Peek())
	next.CollapseTiming = agent.CollapseTiming(d.CollapseTiming.Peek())
	next.UsageMode = agent.PerformanceUsageMode(d.UsageMode.Peek())
	next.MaxToolSteps = int(d.MaxToolSteps.Peek())
	next.CompactAfterMsgs = int(d.CompactAfterMsgs.Peek())
	next.SearchProvider = d.SearchProvider.Peek()
	next.EnablePubMed = d.EnablePubMed.Peek()
	next.EnableLazyMCP = d.EnableLazyMCP.Peek()
	next.ModeLabShield = d.ModeLabShield.Peek()
	next.AlwaysAskEdit = d.AlwaysAskEdit.Peek()
	next.MaskSecrets = true // security invariant: always enabled
	s.Settings.Set(next)
	s.SelectedModel.Set(next.ModelID)
	u := s.Usage.Peek()
	u.MaxToolSteps = next.MaxToolSteps
	s.Usage.Set(u)
	return next
}

// SetAPIKey stores the model credential write-only without echoing raw text in Settings.
func (s *ChatStore) SetAPIKey(raw string) {
	trimmed := strings.TrimSpace(raw)
	s.mu.Lock()
	s.apiKey = trimmed
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.APIKeySet = trimmed != ""
	st.APIKeyMasked = agent.MaskSecret(trimmed)
	s.Settings.Set(st)
	if draft != nil {
		draft.APIKeySet.Set(st.APIKeySet)
	}
}

// APIKey returns the stored model credential for in-process model wiring.
// Callers must never log or serialize the returned value.
func (s *ChatStore) APIKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apiKey
}

// ExaKey returns the stored Exa credential for in-process router wiring.
// Callers must never log or serialize the returned value.
func (s *ChatStore) ExaKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exaKey
}

// ClearAPIKey removes the stored model credential.
func (s *ChatStore) ClearAPIKey() {
	s.mu.Lock()
	s.apiKey = ""
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.APIKeySet = false
	st.APIKeyMasked = ""
	s.Settings.Set(st)
	if draft != nil {
		draft.APIKeySet.Set(false)
	}
}

// SetExaKey stores the Exa search credential write-only.
func (s *ChatStore) SetExaKey(raw string) {
	trimmed := strings.TrimSpace(raw)
	s.mu.Lock()
	s.exaKey = trimmed
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.ExaKeySet = trimmed != ""
	st.ExaKeyMasked = agent.MaskSecret(trimmed)
	s.Settings.Set(st)
	if draft != nil {
		draft.ExaKeySet.Set(st.ExaKeySet)
	}
}

// ClearExaKey removes the stored Exa search credential.
func (s *ChatStore) ClearExaKey() {
	s.mu.Lock()
	s.exaKey = ""
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.ExaKeySet = false
	st.ExaKeyMasked = ""
	s.Settings.Set(st)
	if draft != nil {
		draft.ExaKeySet.Set(false)
	}
}

// SetComposerDraft updates the composer input text signal.
func (s *ChatStore) SetComposerDraft(draft string) {
	if s == nil || s.Input == nil {
		return
	}
	s.Input.Set(draft)
}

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
	s.syncTurnsLocked()
	s.Streaming.Set(true)
	return asstTurn
}

func (s *ChatStore) ensureAssistantTurnLocked(turnID string) *agent.TurnModel {
	if turnID == "" {
		turnID = "turn-active"
	}
	if tm, ok := s.turns[turnID]; ok {
		return tm
	}
	tm := agent.NewTurnModel(turnID, false, "")
	s.turns[turnID] = tm
	s.turnOrd = append(s.turnOrd, turnID)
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

// ApplyEvent projects one control.HarnessEvent into the reactive UI Signals.
// Safe to call directly from tests or EventBus subscribers (wrapped in c.Post when in a live MyGo window).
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
	turnID := ev.TurnID
	if ev.Kind == control.EventToolResult && ev.SourceURI != "" && turnID == "" {
		for i := len(s.turnOrd) - 1; i >= 0; i-- {
			if candidate := s.turns[s.turnOrd[i]]; candidate != nil && !candidate.Mine {
				turnID = candidate.ID
				break
			}
		}
	}
	tm := s.ensureAssistantTurnLocked(turnID)
	switch ev.Kind {
	case control.EventTextDelta:
		tm.Text.Set(tm.Text.Peek() + ev.Text)
	case control.EventThinkingDelta:
		tm.Thinking.Set(tm.Thinking.Peek() + ev.Text)
	case control.EventToolStarted:
		acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
		acts = append(acts, agent.ActivityItem{
			ID:       fmt.Sprintf("%s-%d", ev.ToolName, len(acts)+1),
			ToolName: ev.ToolName,
			Status:   agent.StatusRunning,
		})
		tm.Activities.Set(acts)
	case control.EventToolResult:
		acts := append([]agent.ActivityItem(nil), tm.Activities.Peek()...)
		updated := false
		for i := len(acts) - 1; i >= 0; i-- {
			if acts[i].ToolName == ev.ToolName && acts[i].Status == agent.StatusRunning {
				if ev.IsError {
					acts[i].Status = agent.StatusFailed
					acts[i].Error = ev.Error
				} else {
					acts[i].Status = agent.StatusCompleted
				}
				updated = true
				break
			}
		}
		if !updated {
			st := agent.StatusCompleted
			if ev.IsError {
				st = agent.StatusFailed
			}
			acts = append(acts, agent.ActivityItem{
				ID:       fmt.Sprintf("%s-%d", ev.ToolName, len(acts)+1),
				ToolName: ev.ToolName,
				Status:   st,
				Error:    ev.Error,
			})
		}
		tm.Activities.Set(acts)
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
	case control.EventApprovalRequired:
		tm.Approval.Set(&agent.ApprovalSpec{
			InterruptID: ev.InterruptID,
			DiffPreview: ev.DiffPreview,
			ModeLab:     s.Settings.Peek().ModeLabShield,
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
	case control.EventTurnCompleted:
		tm.Done.Set(true)
		tm.Status.Set(agent.StatusCompleted)
		if s.Settings.Peek().CollapseTiming == agent.CollapseOnCompletion {
			tm.Expanded.Set(false)
		}
		s.Streaming.Set(false)
	}
}

// RecordTurnUsage accumulates token & prompt-cache stats returned by Session.Send.
func (s *ChatStore) RecordTurnUsage(inputTokens, cachedTokens, outputTokens int) {
	u := s.Usage.Peek()
	u.InputTokens += inputTokens
	u.CachedTokens += cachedTokens
	u.OutputTokens += outputTokens
	s.Usage.Set(u)
}

// HydratePending restores a cross-process pending approval card returned by Session.PendingApproval().
func (s *ChatStore) HydratePending(req *asternous.ApprovalReq) {
	if req == nil || req.InterruptID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tm := s.ensureAssistantTurnLocked("restored-approval")
	tm.Done.Set(true)
	tm.Status.Set(agent.StatusWaiting)
	tm.Approval.Set(&agent.ApprovalSpec{
		InterruptID:  req.InterruptID,
		URI:          req.URI,
		ExpectedHash: req.ExpectedHash,
		DiffPreview:  req.DiffPreview,
		ModeLab:      s.Settings.Peek().ModeLabShield,
	})
}

// ClearApproval removes the pending approval card on a turn after user decision.
func (s *ChatStore) ClearApproval(interruptID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.turnOrd {
		tm := s.turns[id]
		if tm == nil {
			continue
		}
		if ap := tm.Approval.Peek(); ap != nil && ap.InterruptID == interruptID {
			tm.Approval.Set(nil)
			tm.Status.Set(agent.StatusCompleted)
		}
	}
}

// AddAttachment stages a file or image attachment in the Composer.
func (s *ChatStore) AddAttachment(att PendingAttachment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if att.ID == "" {
		s.nextSeq++
		att.ID = fmt.Sprintf("att-%d", s.nextSeq)
	}
	list := append([]PendingAttachment(nil), s.Attachments.Peek()...)
	list = append(list, att)
	s.syncAttachmentsLocked(list)
}

// RemoveAttachment removes a staged attachment by ID.
func (s *ChatStore) RemoveAttachment(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.Attachments.Peek()
	next := make([]PendingAttachment, 0, len(cur))
	for _, a := range cur {
		if a.ID != id {
			next = append(next, a)
		}
	}
	s.syncAttachmentsLocked(next)
}

// ClearAttachments empties staged attachments.
func (s *ChatStore) ClearAttachments() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncAttachmentsLocked(nil)
}

// DrainAttachments returns and clears staged attachments as core Attachment values.
func (s *ChatStore) DrainAttachments() []asternous.Attachment {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.Attachments.Peek()
	if len(cur) == 0 {
		return nil
	}
	out := make([]asternous.Attachment, 0, len(cur))
	for _, a := range cur {
		k := a.Kind
		if k != "image" {
			k = "text"
		}
		out = append(out, asternous.Attachment{
			Kind:     k,
			MIMEType: a.MIMEType,
			Data:     a.Data,
		})
	}
	s.syncAttachmentsLocked(nil)
	return out
}

func (s *ChatStore) syncAttachmentsLocked(list []PendingAttachment) {
	s.Attachments.Set(list)
	chips := make([]agent.AttachmentChip, 0, len(list))
	for _, a := range list {
		chips = append(chips, agent.AttachmentChip{
			ID:        a.ID,
			Name:      a.Name,
			Kind:      a.Kind,
			SizeBytes: int64(len(a.Data)),
		})
	}
	s.AttachmentChips.Set(chips)
}

// SelectModel updates SelectedModel and aligns Settings.Dialect/BaseURL/ModelID.
func (s *ChatStore) SelectModel(modelID string) {
	s.SelectedModel.Set(modelID)
	st := ApplyModelPreset(s.Settings.Peek(), modelID)
	s.Settings.Set(st)
	s.mu.Lock()
	draft := s.settingsDraft
	s.mu.Unlock()
	if draft != nil {
		draft.Dialect.Set(string(st.Dialect))
		draft.BaseURL.Set(st.BaseURL)
		draft.ModelID.Set(st.ModelID)
	}
}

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
	list = append(list, SessionMeta{
		ID:        id,
		Title:     title,
		DocID:     docID,
		UpdatedAt: time.Now(),
	})
	s.Sessions.Set(list)
	s.ActiveSessionID.Set(id)
	s.turns = make(map[string]*agent.TurnModel)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)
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

// applySceneUpdatedLocked projects EventSceneUpdated onto the target turn.
// Caller holds s.mu. Reuses any existing SceneCardState by SceneID via
// ApplyAuthoritativeSnapshot and mounts via TurnModel.UpsertPart so
// multi-scene turns never overwrite earlier scenes.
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

// HydrateScenes mounts restored scenes from SceneStoreHost.SnapshotScenes() JSON
// onto the latest assistant turn (or a "restored-scenes" turn if none exists).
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

// HydrateDrafts restores session-scoped Chat draft widgets onto the active or
// restored assistant turn without touching formal .asterml documents.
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

// ClearTurns drops all turns (used on session switch; restored scenes arrive
// via the next turn's prompt suffix / SceneUpdated events).
func (s *ChatStore) ClearTurns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turns = make(map[string]*agent.TurnModel)
	s.turnOrd = nil
	s.sceneCards = make(map[string]*vizui.SceneCardState)
	s.draftCards = make(map[string]*DraftWidgetCardState)
	s.syncTurnsLocked()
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

// AttachInteractiveSceneWithPatch is AttachInteractiveScene with the store's
// OnPatchScene wired onto the card.
func (s *ChatStore) AttachInteractiveSceneWithPatch(turnID string, sc *asterviz.InteractiveScene) {
	s.AttachInteractiveScene(turnID, sc)
}

// BindBus subscribes to a control.EventBus and forwards events via postFn (e.g. c.Post).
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
