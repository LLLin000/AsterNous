// Package ui provides AsterNous's Pure-Go MyGo frontend module, implementing
// Tern-OMP native GUI grammar (Overlay Sheets, unified /login & /model pickers,
// 12 curated slash commands, floating composer island with 1px->2px real-window
// context meter, calm work folds, 500ms approval arming, dual steering/follow-up
// queue, session reload, compaction dividers, /skills, /mcp, and ultra-thin Settings)
// while reusing AsterUI primitives and preserving AsterLab's DraftWidget cards.
package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/model"
)

const (
	// ApproveArmDuration matches omp's APPROVE_ARM_MS=500ms guard preventing
	// an in-flight keystroke from accidentally approving a write interrupt.
	ApproveArmDuration = 500 * time.Millisecond

	// PasteCollapseMaxLines / PasteCollapseMaxChars trigger paste-to-chip collapse.
	PasteCollapseMaxLines = 12
	PasteCollapseMaxChars = 1200

	// CollapsedSubagentLimit caps simultaneously shown subagent progress cards.
	CollapsedSubagentLimit = 4
)

// OverlayKind identifies which Tern-OMP overlay sheet is currently open.
type OverlayKind string

const (
	OverlayNone     OverlayKind = ""
	OverlayLogin    OverlayKind = "login"
	OverlayLogout   OverlayKind = "logout"
	OverlayModel    OverlayKind = "model"
	OverlaySessions OverlayKind = "sessions"
	OverlaySkills   OverlayKind = "skills"
	OverlayMCP      OverlayKind = "mcp"
	OverlayUsage    OverlayKind = "usage"
)

// SettingsSection identifies one of the researcher-facing settings panels.
type SettingsSection int

const (
	SectionModels SettingsSection = iota
	SectionAgentLoop
	SectionKnowledge
	SectionSafety
	SectionTrace
)

// ToolCallMeta retains rich execution metadata that AsterUI/agent.ActivityItem
// does not store directly (exact CallID, Spilled, TxCommitted, TxAffectedIDs).
type ToolCallMeta struct {
	CallID        string
	ToolName      string
	DurationMs    int64
	Output        string
	DiffPreview   string
	Spilled       bool
	TxCommitted   bool
	TxAffectedIDs []string
	IsError       bool
	Error         string
}

// SubagentStatus tracks live progress of a delegated subagent run.
type SubagentStatus struct {
	AgentID      string
	ParentTurnID string
	Text         string
	UpdatedAt    time.Time
	Done         bool
	IsError      bool
}

// CompactionDivider captures an inline 1px hairline compaction marker.
type CompactionDivider struct {
	ID                  string
	CompactedCount      int
	PreservedInvariants []string
	Summary             string
	Label               string
	Timestamp           time.Time
}

// AskUserEcho records a user's selected/typed answer (or skip) to an ask_user
// prompt so it remains visibly echoed in the chat feed after the dock closes.
type AskUserEcho struct {
	InterruptID string
	Question    string
	Answer      string
	Skipped     bool
}

// TurnExt stores AsterNous-specific reactive extensions keyed per TurnModel.ID
// without modifying AsterUI/agent.TurnModel.
type TurnExt struct {
	EntryID     string
	ToolMeta    map[string]ToolCallMeta // keyed by CallID / ToolCallID
	Subagents   *ui.Signal[[]SubagentStatus]
	Compactions *ui.Signal[[]CompactionDivider]
	Artifacts   *ui.Signal[[]chatfence.MediaArtifact]
	AskAnswers  *ui.Signal[[]AskUserEcho]
	Cancelled   *ui.Signal[bool]
	StartedAt   time.Time
	FinishedAt  time.Time
	ThinkingMs  *ui.Signal[int64]
	TxSummary   *ui.Signal[string]
	TxDiff      *ui.Signal[string]
}

// UIError powers the docked non-focus-stealing error banner above the composer.
type UIError struct {
	Code        string
	Headline    string
	Details     string
	RetryPrompt string
	Timestamp   time.Time
}

// BranchOption represents a selectable branch label in the session header.
type BranchOption struct {
	EntryID string
	Label   string
}

// MCPServerEntry describes a configured remote MCP server shown in /mcp.
type MCPServerEntry struct {
	Name     string
	Endpoint string
	Enabled  bool
	Tools    int
	Status   string
}

// SessionHooks allows overlays, composer commands, and transcript actions to
// invoke live session operations cleanly in both live and test setups.
type SessionHooks struct {
	OnBranch            func(fromEntryID, label string) (string, error)
	OnRewind            func(toEntryID string) error
	OnCompact           func() error
	OnHandoff           func(localOnly bool) (string, string, error)
	OnQueueFollowUp     func(msg string)
	OnRemoveSteering    func(idx int)
	OnRemoveFollowUp    func(idx int)
	OnApproveSession    func(interruptID string)
	OnAnswerAskUser     func(interruptID, answer string)
	OnDenyAndSteer      func(interruptID, feedback string)
	OnRetryLast         func(prompt string)
	OnRefreshList       func() ([]SessionMeta, error)
	OnSwitchSession     func(sessionID string) error
	OnNewSession        func()
	OnOpenMediaArtifact func(path string)
}

// TraceSnapshot summarizes session telemetry for SectionTrace.
type TraceSnapshot struct {
	TotalTurns   int
	ToolCalls    int
	ToolErrors   int
	CacheHitRate float64
}

// ChatStore is the headless Signal-backed ViewModel connecting
// control.EventBus, auth.Store, and asternous.Session to the Tern-OMP UI.
type ChatStore struct {
	mu              sync.Mutex
	turns           map[string]*agent.TurnModel
	turnExt         map[string]*TurnExt
	turnOrd         []string
	sceneCards      map[string]*vizui.SceneCardState
	draftCards      map[string]*DraftWidgetCardState
	settingsDraft   *SettingsDraft
	nextSeq         int
	apiKey          string
	exaKey          string
	authStore       *auth.Store
	skillsReg       *asternous.SkillsRegistry
	mcpReg          *asternous.MCPRegistry
	approvalMetaMu  sync.Mutex
	approvalArmedAt map[string]time.Time
	approvalForced  map[string]bool
	lastPrompt      string
	activeModelProv string

	Turns                *ui.Signal[[]*agent.TurnModel]
	Input                *ui.Signal[string]
	Streaming            *ui.Signal[bool]
	Effort               *ui.Signal[agent.EffortLevel]
	Usage                *ui.Signal[agent.UsageSnapshot]
	Settings             *ui.Signal[SettingsState]
	Trace                *ui.Signal[TraceSnapshot]
	ActiveTab            *ui.Signal[int] // 0 = Chat, 1 = Settings
	MobilePreview        *ui.Signal[bool]
	DebugMode            *ui.Signal[bool]
	ModeLab              *ui.Signal[bool]
	SettingsPage         *ui.Signal[SettingsSection]
	MobileInDetail       *ui.Signal[bool]
	Sessions             *ui.Signal[[]SessionMeta]
	ActiveSessionID      *ui.Signal[string]
	ActiveBranch         *ui.Signal[string]
	Branches             *ui.Signal[[]BranchOption]
	Ledger               *ui.Signal[[]asternous.WorkspaceEntry]
	LedgerExpanded       *ui.Signal[bool]
	Attachments          *ui.Signal[[]PendingAttachment]
	AttachmentChips      *ui.Signal[[]agent.AttachmentChip]
	SelectedModel        *ui.Signal[string]
	ModelPickerOpen      *ui.Signal[bool]
	AdvancedSettingsOpen *ui.Signal[bool]
	ProbedModels         *ui.Signal[[]model.CatalogEntry]
	RecentModels         *ui.Signal[[]string]
	AuthVersion          *ui.Signal[int]
	Overlay              *ui.Signal[OverlayKind]
	OverlayHost          *ui.Signal[string]
	LoginTargetID        *ui.Signal[string]
	OverlayQuery         *ui.Signal[string]
	PendingSteerings     *ui.Signal[[]string]
	PendingFollowUps     *ui.Signal[[]string]
	LastError            *ui.Signal[*UIError]
	ErrorExpanded        *ui.Signal[bool]
	SlashOpen            *ui.Signal[bool]
	SlashMode            *ui.Signal[string] // "/" | "@"
	SlashQuery           *ui.Signal[string]
	LearnedHints         *ui.Signal[map[string]int]
	Compactions          *ui.Signal[[]CompactionDivider]
	GlobalStatus         *ui.Signal[string]
	MCPConfigs           *ui.Signal[[]MCPServerEntry]
	ConnStatus           *ui.Signal[string]
	ConnLatencyMs        *ui.Signal[int64]
	ConnError            *ui.Signal[string]

	// RootOverlayMounted is set by host apps (e.g. AsterLab) that mount
	// RenderRootOverlays at the root window layer so RenderChat and
	// RenderSettings do not render duplicate or nested overlays.
	RootOverlayMounted bool
	// OnRequestCloseHostSettings is invoked before opening a root overlay from
	// Settings so modals like /login float standalone without Settings behind them.
	OnRequestCloseHostSettings func()

	// VaultRoot optionally supplies the workspace root directory so local
	// relative image paths in Markdown resolve safely inside chatfence.
	VaultRoot string

	// Callbacks
	Hooks                  SessionHooks
	OnInsertAsterML        func(string)
	OnInsertAsterMLChecked func(string) bool
	OnTestConnection       func(SettingsState)
	OnPatchScene           func(sceneID, inputID string, value float64) (string, error)
	OnPatchSceneState      func(sceneID, stateID string, value any) (string, error)
	OnMutateScene          func(sceneID, snapshotJSON string) error
	OnUpsertLedger         func(asternous.WorkspaceEntry) error
	OnPatchDraftWidget     func(draftID string, patch map[string]any) (*asternous.DraftWidget, error)
	OnCommitDraftWidget    func(draftID string) (asternous.ACIResponse, error)
}

// NewChatStore creates a reactive ChatStore ready for headless tests or MyGo rendering.
func NewChatStore() *ChatStore {
	def := DefaultSettings()
	s := &ChatStore{
		turns:                make(map[string]*agent.TurnModel),
		turnExt:              make(map[string]*TurnExt),
		sceneCards:           make(map[string]*vizui.SceneCardState),
		draftCards:           make(map[string]*DraftWidgetCardState),
		approvalArmedAt:      make(map[string]time.Time),
		approvalForced:       make(map[string]bool),
		Turns:                ui.NewSignalFunc[[]*agent.TurnModel](nil, nil),
		Input:                ui.NewSignal(""),
		Streaming:            ui.NewSignal(false),
		Effort:               ui.NewSignal(def.Effort),
		Usage:                ui.NewSignal(agent.UsageSnapshot{MaxToolSteps: def.MaxToolSteps}),
		Settings:             ui.NewSignal(def),
		Trace:                ui.NewSignal(TraceSnapshot{}),
		ActiveTab:            ui.NewSignal(0),
		MobilePreview:        ui.NewSignal(false),
		DebugMode:            ui.NewSignal(false),
		ModeLab:              ui.NewSignal(def.ModeLabShield),
		SettingsPage:         ui.NewSignal(SectionModels),
		MobileInDetail:       ui.NewSignal(false),
		Sessions:             ui.NewSignalFunc[[]SessionMeta](nil, nil),
		ActiveSessionID:      ui.NewSignal("default"),
		ActiveBranch:         ui.NewSignal(""),
		Branches:             ui.NewSignalFunc[[]BranchOption](nil, nil),
		Ledger:               ui.NewSignalFunc[[]asternous.WorkspaceEntry](nil, nil),
		LedgerExpanded:       ui.NewSignal(false),
		Attachments:          ui.NewSignalFunc[[]PendingAttachment](nil, nil),
		AttachmentChips:      ui.NewSignalFunc[[]agent.AttachmentChip](nil, nil),
		SelectedModel:        ui.NewSignal(def.ModelID),
		ModelPickerOpen:      ui.NewSignal(false),
		AdvancedSettingsOpen: ui.NewSignal(false),
		ProbedModels:         ui.NewSignalFunc[[]model.CatalogEntry](nil, nil),
		RecentModels:         ui.NewSignalFunc[[]string]([]string{def.ModelID}, nil),
		AuthVersion:          ui.NewSignal(0),
		Overlay:              ui.NewSignal(OverlayNone),
		OverlayHost:          ui.NewSignal(""),
		LoginTargetID:        ui.NewSignal(""),
		OverlayQuery:         ui.NewSignal(""),
		PendingSteerings:     ui.NewSignalFunc[[]string](nil, nil),
		PendingFollowUps:     ui.NewSignalFunc[[]string](nil, nil),
		LastError:            ui.NewSignal[*UIError](nil),
		ErrorExpanded:        ui.NewSignal(false),
		SlashOpen:            ui.NewSignal(false),
		SlashMode:            ui.NewSignal(""),
		SlashQuery:           ui.NewSignal(""),
		LearnedHints:         ui.NewSignalFunc[map[string]int](map[string]int{}, nil),
		Compactions:          ui.NewSignalFunc[[]CompactionDivider](nil, nil),
		GlobalStatus:         ui.NewSignal(""),
		MCPConfigs:           ui.NewSignalFunc[[]MCPServerEntry](nil, nil),
		ConnStatus:           ui.NewSignal(""),
		ConnLatencyMs:        ui.NewSignal[int64](0),
		ConnError:            ui.NewSignal(""),
	}
	return s
}

func (s *ChatStore) ensureTurnExtLocked(turnID string) *TurnExt {
	if s.turnExt == nil {
		s.turnExt = make(map[string]*TurnExt)
	}
	if ext, ok := s.turnExt[turnID]; ok {
		return ext
	}
	ext := &TurnExt{
		ToolMeta:    make(map[string]ToolCallMeta),
		Subagents:   ui.NewSignalFunc[[]SubagentStatus](nil, nil),
		Compactions: ui.NewSignalFunc[[]CompactionDivider](nil, nil),
		Artifacts:   ui.NewSignalFunc[[]chatfence.MediaArtifact](nil, nil),
		AskAnswers:  ui.NewSignalFunc[[]AskUserEcho](nil, nil),
		Cancelled:   ui.NewSignal(false),
		StartedAt:   time.Now(),
		ThinkingMs:  ui.NewSignal[int64](0),
		TxSummary:   ui.NewSignal(""),
		TxDiff:      ui.NewSignal(""),
	}
	s.turnExt[turnID] = ext
	return ext
}

// isPendingAskUser reports whether interruptID (or the latest pending approval
// if interruptID is empty) is an ask_user prompt.
func (s *ChatStore) isPendingAskUser(interruptID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		tm := s.turns[s.turnOrd[i]]
		if tm == nil || tm.Mine {
			continue
		}
		if sp := tm.Approval.Peek(); sp != nil {
			if interruptID != "" && sp.InterruptID != interruptID {
				continue
			}
			return sp.URI == askUserPromptURI
		}
	}
	return false
}

// RecordAskUserAnswer echoes the user's selected/typed answer (or skip) on the
// turn that requested interruptID so it stays visible in the chat transcript.
func (s *ChatStore) RecordAskUserAnswer(interruptID, answer string, skipped bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var targetTurn *agent.TurnModel
	var question string
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		tm := s.turns[s.turnOrd[i]]
		if tm == nil || tm.Mine {
			continue
		}
		if sp := tm.Approval.Peek(); sp != nil && (interruptID == "" || sp.InterruptID == interruptID) && sp.URI == askUserPromptURI {
			targetTurn = tm
			question = parseAskUserPrompt(sp.DiffPreview).Question
			break
		}
	}
	if targetTurn == nil {
		for i := len(s.turnOrd) - 1; i >= 0; i-- {
			if tm := s.turns[s.turnOrd[i]]; tm != nil && !tm.Mine {
				targetTurn = tm
				break
			}
		}
	}
	if targetTurn == nil {
		return
	}
	ext := s.ensureTurnExtLocked(targetTurn.ID)
	cur := append([]AskUserEcho(nil), ext.AskAnswers.Peek()...)
	if interruptID != "" {
		for _, existing := range cur {
			if existing.InterruptID == interruptID {
				return
			}
		}
	}
	cur = append(cur, AskUserEcho{
		InterruptID: interruptID,
		Question:    strings.TrimSpace(question),
		Answer:      strings.TrimSpace(answer),
		Skipped:     skipped,
	})
	ext.AskAnswers.Set(cur)
}

// TurnExtOf returns reactive extensions for turnID (safe for rendering).
func (s *ChatStore) TurnExtOf(turnID string) *TurnExt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureTurnExtLocked(turnID)
}

// OpenOverlay opens the requested Tern-OMP overlay sheet on the chat surface
// (or preserves the active host if switching overlays inside Settings).
func (s *ChatStore) OpenOverlay(kind OverlayKind, targetID ...string) {
	host := ""
	if s.Overlay != nil && s.Overlay.Peek() != OverlayNone && s.OverlayHost != nil {
		host = s.OverlayHost.Peek()
	}
	s.OpenOverlayFrom(host, kind, targetID...)
}

// OpenOverlayFrom opens the requested Tern-OMP overlay sheet scoped to a
// specific host surface ("" for chat, "settings" for SettingsView) so concurrent
// mounted surfaces never render duplicate overlays.
func (s *ChatStore) OpenOverlayFrom(host string, kind OverlayKind, targetID ...string) {
	if s.RootOverlayMounted {
		host = ""
	}
	if s.OverlayHost != nil {
		s.OverlayHost.Set(host)
	}
	if s.OverlayQuery != nil {
		s.OverlayQuery.Set("")
	}
	if len(targetID) > 0 && s.LoginTargetID != nil {
		s.LoginTargetID.Set(targetID[0])
	} else if s.LoginTargetID != nil && kind != OverlayLogin {
		s.LoginTargetID.Set("")
	}
	if s.ModelPickerOpen != nil {
		s.ModelPickerOpen.Set(kind == OverlayModel)
	}
	if s.Overlay != nil {
		s.Overlay.Set(kind)
	}
}

// CloseOverlay dismisses the active overlay sheet.
func (s *ChatStore) CloseOverlay() {
	if s.Overlay != nil {
		s.Overlay.Set(OverlayNone)
	}
	if s.OverlayHost != nil {
		s.OverlayHost.Set("")
	}
	if s.ModelPickerOpen != nil {
		s.ModelPickerOpen.Set(false)
	}
	if s.OverlayQuery != nil {
		s.OverlayQuery.Set("")
	}
	if s.LoginTargetID != nil {
		s.LoginTargetID.Set("")
	}
}

// EstimateSessionTokens estimates active context token load from usage + turn text.
func (s *ChatStore) EstimateSessionTokens() int {
	u := s.Usage.Peek()
	if total := u.InputTokens + u.OutputTokens; total > 0 {
		return total
	}
	chars := 0
	for _, tm := range s.Turns.Peek() {
		if tm == nil {
			continue
		}
		chars += len([]rune(tm.Text.Peek()))
		chars += len([]rune(tm.Thinking.Peek()))
	}
	if chars == 0 {
		return 0
	}
	// Approximate ~2 chars/token for mixed Chinese + scientific prose.
	est := chars / 2
	if est < 1 {
		est = 1
	}
	return est
}

// ContextWindow returns the real context window for the active model/dialect
// via asternous.ContextWindowFor (never hardcoded 128k!).
func (s *ChatStore) ContextWindow() int {
	st := s.Settings.Peek()
	modelID := s.SelectedModel.Peek()
	if modelID == "" {
		modelID = st.ModelID
	}
	cw := asternous.ContextWindowFor(st.Dialect, modelID)
	if cw <= 0 {
		return 128000
	}
	return cw
}

// ContextFraction returns [0, 1] usage against the active model's real window.
func (s *ChatStore) ContextFraction() float32 {
	cw := s.ContextWindow()
	if cw <= 0 {
		return 0
	}
	toks := s.EstimateSessionTokens()
	f := float32(toks) / float32(cw)
	if f < 0 {
		f = 0
	}
	if f > 1 {
		f = 1
	}
	return f
}

// RecordLearnedHint increments usage count for an auto-retiring composer hint.
func (s *ChatStore) RecordLearnedHint(key string) {
	cur := s.LearnedHints.Peek()
	next := make(map[string]int, len(cur)+1)
	for k, v := range cur {
		next[k] = v
	}
	next[key]++
	s.LearnedHints.Set(next)
}

// SetComposerDraft updates the composer input text signal.
func (s *ChatStore) SetComposerDraft(draft string) {
	if s == nil || s.Input == nil {
		return
	}
	s.Input.Set(draft)
}

// PasteMaybeCollapse checks whether pasted text exceeds PasteCollapseMaxLines
// or PasteCollapseMaxChars; if so, it stages a removable collapsed paste chip
// and returns (true, ""). Otherwise returns (false, text).
func (s *ChatStore) PasteMaybeCollapse(text string) (bool, string) {
	lines := strings.Count(text, "\n") + 1
	runes := len([]rune(text))
	if lines <= PasteCollapseMaxLines && runes <= PasteCollapseMaxChars {
		return false, text
	}
	s.AddAttachment(PendingAttachment{
		Name:           fmt.Sprintf("长文本片段 · %d 行", lines),
		Kind:           "paste",
		MIMEType:       "text/plain",
		Data:           []byte(text),
		CollapsedPaste: true,
		LineCount:      lines,
	})
	return true, ""
}

// PushSteering appends a pending mid-turn steering pill in the composer stack.
func (s *ChatStore) PushSteering(msg string) {
	m := strings.TrimSpace(msg)
	if m == "" {
		return
	}
	cur := append([]string(nil), s.PendingSteerings.Peek()...)
	cur = append(cur, m)
	s.PendingSteerings.Set(cur)
}

// RemoveSteering removes a queued steering pill by index and returns its text.
func (s *ChatStore) RemoveSteering(idx int) (string, bool) {
	cur := s.PendingSteerings.Peek()
	if idx < 0 || idx >= len(cur) {
		return "", false
	}
	removed := cur[idx]
	next := append([]string(nil), cur[:idx]...)
	next = append(next, cur[idx+1:]...)
	s.PendingSteerings.Set(next)
	return removed, true
}

// PushFollowUp appends a pending after-yield follow-up pill in the composer stack.
func (s *ChatStore) PushFollowUp(msg string) {
	m := strings.TrimSpace(msg)
	if m == "" {
		return
	}
	cur := append([]string(nil), s.PendingFollowUps.Peek()...)
	cur = append(cur, m)
	s.PendingFollowUps.Set(cur)
}

// RemoveFollowUp removes a queued follow-up pill by index and returns its text.
func (s *ChatStore) RemoveFollowUp(idx int) (string, bool) {
	cur := s.PendingFollowUps.Peek()
	if idx < 0 || idx >= len(cur) {
		return "", false
	}
	removed := cur[idx]
	next := append([]string(nil), cur[:idx]...)
	next = append(next, cur[idx+1:]...)
	s.PendingFollowUps.Set(next)
	return removed, true
}

// PopFollowUp dequeues the oldest follow-up message.
func (s *ChatStore) PopFollowUp() (string, bool) {
	return s.RemoveFollowUp(0)
}

// ClearLastError dismisses the docked non-focus-stealing error banner.
func (s *ChatStore) ClearLastError() {
	s.LastError.Set(nil)
	s.ErrorExpanded.Set(false)
}

// SetLastError populates the docked error banner without stealing composer focus.
func (s *ChatStore) SetLastError(code, msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		s.LastError.Set(nil)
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
	s.mu.Lock()
	retry := s.lastPrompt
	s.mu.Unlock()
	s.LastError.Set(&UIError{
		Code:        strings.TrimSpace(code),
		Headline:    headline,
		Details:     details,
		RetryPrompt: retry,
		Timestamp:   time.Now(),
	})
	s.ErrorExpanded.Set(false)
}

// IsApprovalArmed reports whether interruptID has remained mounted for at least
// ApproveArmDuration (500ms), guarding against accidental key-in-flight confirms.
func (s *ChatStore) IsApprovalArmed(interruptID string, now time.Time) bool {
	s.approvalMetaMu.Lock()
	armedAt, ok := s.approvalArmedAt[interruptID]
	s.approvalMetaMu.Unlock()
	if !ok {
		return true
	}
	return now.Sub(armedAt) >= ApproveArmDuration
}

// SetApprovalArmedAt allows deterministic unit testing of the 500ms arming delay.
func (s *ChatStore) SetApprovalArmedAt(interruptID string, at time.Time) {
	s.approvalMetaMu.Lock()
	if s.approvalArmedAt == nil {
		s.approvalArmedAt = make(map[string]time.Time)
	}
	s.approvalArmedAt[interruptID] = at
	s.approvalMetaMu.Unlock()
}

func (s *ChatStore) armApprovalIfUnset(interruptID string) {
	if s == nil || interruptID == "" {
		return
	}
	s.approvalMetaMu.Lock()
	if s.approvalArmedAt == nil {
		s.approvalArmedAt = make(map[string]time.Time)
	}
	if _, exists := s.approvalArmedAt[interruptID]; !exists {
		s.approvalArmedAt[interruptID] = time.Now()
	}
	s.approvalMetaMu.Unlock()
}

func (s *ChatStore) clearApprovalMeta(interruptID string) {
	if s == nil || interruptID == "" {
		return
	}
	s.approvalMetaMu.Lock()
	delete(s.approvalArmedAt, interruptID)
	delete(s.approvalForced, interruptID)
	s.approvalMetaMu.Unlock()
}

// SetApprovalForced records whether interruptID requires explicit per-action
// confirmation (hiding "本会话允许" and refusing session grants).
func (s *ChatStore) SetApprovalForced(interruptID string, forced bool) {
	if s == nil || interruptID == "" {
		return
	}
	s.approvalMetaMu.Lock()
	if s.approvalForced == nil {
		s.approvalForced = make(map[string]bool)
	}
	if forced {
		s.approvalForced[interruptID] = true
	} else {
		delete(s.approvalForced, interruptID)
	}
	s.approvalMetaMu.Unlock()
}

// IsApprovalForced reports whether interruptID is an irreversible/destructive
// action that forbids session-wide grants.
func (s *ChatStore) IsApprovalForced(interruptID string) bool {
	if s == nil || interruptID == "" {
		return false
	}
	s.approvalMetaMu.Lock()
	forced := s.approvalForced[interruptID]
	s.approvalMetaMu.Unlock()
	return forced
}

// isProtocolDocWriteURI reports whether uri targets a formal .asterml protocol
// design document protected by ModeLab during live bench execution. Benchtop
// domain URIs (pantry://, vivarium://, run://, timer://, calendar://,
// gallery://, krt://, ui://, cfg://, eval://, ask_user://) are never blocked.
func isProtocolDocWriteURI(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	if u == "" {
		return false
	}
	if strings.HasPrefix(u, "asterml://") {
		return true
	}
	if strings.HasPrefix(u, "vault://") {
		path := strings.TrimPrefix(u, "vault://")
		if idx := strings.IndexAny(path, "?#"); idx >= 0 {
			path = path[:idx]
		}
		return strings.HasSuffix(path, ".asterml")
	}
	if strings.Contains(u, "://") {
		return false
	}
	if idx := strings.IndexAny(u, "?#"); idx >= 0 {
		u = u[:idx]
	}
	return strings.HasSuffix(u, ".asterml")
}

// RecordTurnUsage accumulates token & prompt-cache stats returned by Session.Send.
func (s *ChatStore) RecordTurnUsage(inputTokens, cachedTokens, outputTokens int) {
	u := s.Usage.Peek()
	u.InputTokens += inputTokens
	u.CachedTokens += cachedTokens
	u.OutputTokens += outputTokens
	s.Usage.Set(u)
}

// HydratePending restores a pending approval card returned by Session.PendingApproval(),
// deduplicating by InterruptID so live turns never spawn phantom duplicate bubbles.
func (s *ChatStore) HydratePending(req *asternous.ApprovalReq) {
	s.HydratePendingForTurn("", req)
}

// HydratePendingForTurn attaches or updates a pending approval card, preferring
// an existing turn that already owns req.InterruptID (or matches turnID) before
// falling back to a cross-process "restored-approval" turn.
func (s *ChatStore) HydratePendingForTurn(turnID string, req *asternous.ApprovalReq) {
	if req == nil || req.InterruptID == "" {
		return
	}
	s.armApprovalIfUnset(req.InterruptID)
	if req.ForceApproval {
		s.SetApprovalForced(req.InterruptID, true)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	modeLab := (s.ModeLab.Peek() || s.Settings.Peek().ModeLabShield) && isProtocolDocWriteURI(req.URI)
	spec := &agent.ApprovalSpec{
		InterruptID:  req.InterruptID,
		URI:          req.URI,
		ExpectedHash: req.ExpectedHash,
		DiffPreview:  req.DiffPreview,
		ModeLab:      modeLab,
	}

	// 1. Deduplicate by InterruptID: update existing live turn in place.
	for i := len(s.turnOrd) - 1; i >= 0; i-- {
		tm := s.turns[s.turnOrd[i]]
		if tm == nil || tm.Mine {
			continue
		}
		if cur := tm.Approval.Peek(); cur != nil && cur.InterruptID == req.InterruptID {
			tm.Done.Set(true)
			tm.Status.Set(agent.StatusWaiting)
			tm.Approval.Set(spec)
			s.Streaming.Set(false)
			return
		}
	}

	// 2. If turnID matches an existing live assistant turn (e.g. finishTurn raced
	//    ahead of BindBus EventApprovalRequired), attach directly to that turn.
	if turnID != "" {
		if tm := s.turns[turnID]; tm != nil && !tm.Mine {
			tm.Done.Set(true)
			tm.Status.Set(agent.StatusWaiting)
			tm.Approval.Set(spec)
			s.Streaming.Set(false)
			return
		}
	}

	// 3. Cross-process recovery (no live turn exists yet).
	tm := s.ensureAssistantTurnLocked("restored-approval")
	tm.Done.Set(true)
	tm.Status.Set(agent.StatusWaiting)
	tm.Approval.Set(spec)
	s.Streaming.Set(false)
}

// ClearApproval removes the pending approval card on a turn after user decision.
func (s *ChatStore) ClearApproval(interruptID string) {
	s.clearApprovalMeta(interruptID)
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

// AddAttachment stages a file, image, or collapsed paste attachment in the Composer.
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
