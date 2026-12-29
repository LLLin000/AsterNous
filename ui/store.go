// Package ui provides AsterNous's Pure-Go MyGo frontend module, implementing
// Tern-OMP native GUI grammar (Overlay Sheets, unified /login & /model pickers,
// 12 curated slash commands, floating composer island with 1px->2px real-window
// context meter, calm work folds, 500ms approval arming, dual steering/follow-up
// queue, session reload, compaction dividers, /skills, /mcp, and ultra-thin Settings)
// while reusing AsterUI primitives and preserving AsterLab's DraftWidget cards.
package ui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/chatfence"
	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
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

// ReferenceCandidate describes a URI-backed @ reference item returned by
// OnQueryReferences for the composer's @ picker (aligned with read URIs).
type ReferenceCandidate struct {
	Kind     string // "vault" | "pantry" | "vivarium" | "calendar" | "gallery" | "run" | "krt" | "ledger" | "role"
	Label    string
	Subtitle string
	URI      string
}

// TurnTelemetry captures per-turn model usage, latency, throughput, active context, and cost.
type TurnTelemetry struct {
	ModelID          string
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
	ContextTokens    int
	CostUSD          float64
	FirstTokenMs     int64
	DurationMs       int64
	TPS              float64
}

// SubagentToolStep captures a single tool invocation inside a subagent run.
type SubagentToolStep struct {
	ToolName string
	Label    string
	Status   string // "running" | "done" | "error"
	Output   string
}

// SubagentRun tracks live streaming state & reloadable transcript of one subagent.
type SubagentRun struct {
	AgentID       string
	ParentTurnID  string
	TaskTitle     string
	StepLabel     string
	Thinking      string
	Text          string
	Tools         []SubagentToolStep
	ToolStepsUsed int
	InputTokens   int
	OutputTokens  int
	ElapsedMs     int64
	StartedAt     time.Time
	UpdatedAt     time.Time
	Done             bool
	Cancelled        bool
	IsError          bool
	Error            string
	TranscriptLoaded bool
}

// SubagentStatus tracks live progress of a delegated subagent run.
type SubagentStatus struct {
	AgentID      string
	ParentTurnID string
	TaskTitle    string
	Text         string
	UpdatedAt    time.Time
	Done         bool
	Cancelled    bool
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
	EntryID           string
	EntryIDSig        *ui.Signal[string]
	ToolMeta          map[string]ToolCallMeta // keyed by CallID / ToolCallID
	PreToolNarrations *ui.Signal[[]string]
	Subagents         *ui.Signal[[]SubagentStatus]
	Compactions       *ui.Signal[[]CompactionDivider]
	Artifacts         *ui.Signal[[]chatfence.MediaArtifact]
	AskAnswers        *ui.Signal[[]AskUserEcho]
	Cancelled         *ui.Signal[bool]
	StartedAt         time.Time
	FinishedAt        time.Time
	ThinkingMs        *ui.Signal[int64]
	TxSummary         *ui.Signal[string]
	TxDiff            *ui.Signal[string]
	Telemetry         *ui.Signal[TurnTelemetry]
	usageRecorded     bool
	softDoomError     bool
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
	OnBranch                 func(fromEntryID, label string) (string, error)
	OnRewind                 func(toEntryID string) error
	OnCompact                func() error
	OnCompactWithFocus       func(focus string) error
	OnClearHistory           func() error
	OnHandoff                func(localOnly bool) (string, string, error)
	OnQueueFollowUp          func(msg string)
	OnRemoveSteering         func(idx int)
	OnRemoveFollowUp         func(idx int)
	OnApproveSession         func(interruptID string)
	OnAnswerAskUser          func(interruptID, answer string)
	OnDenyAndSteer           func(interruptID, feedback string)
	OnRetryLast              func(prompt string)
	OnRefreshList            func() ([]SessionMeta, error)
	OnSwitchSession          func(sessionID string) error
	OnNewSession             func()
	OnDeleteSession          func(sessionID string) error
	OnRenameSession          func(sessionID, title string) error
	OnSearchSessions         func(query string) ([]SessionMeta, error)
	OnListBranches           func() []tx.BranchLeaf
	OnSwitchBranch           func(entryID string) error
	OnCancelSubagent         func(agentID string) bool
	OnLoadSubagentTranscript func(agentID string) ([]runtime.SubagentTraceEvent, error)
	OnQueryReferences        func(scope, query string) []ReferenceCandidate
	OnOpenMediaArtifact      func(path string)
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
	mu                 sync.Mutex
	turns              map[string]*agent.TurnModel
	turnExt            map[string]*TurnExt
	turnOrd            []string
	sceneCards         map[string]*vizui.SceneCardState
	draftCards         map[string]*DraftWidgetCardState
	settingsDraft      *SettingsDraft
	nextSeq            int
	apiKey             string
	exaKey             string
	authStore          *auth.Store
	skillsReg          *asternous.SkillsRegistry
	mcpReg             *asternous.MCPRegistry
	approvalMetaMu     sync.Mutex
	approvalArmedAt    map[string]time.Time
	approvalForced     map[string]bool
	resolvedApprovals  map[string]bool
	lastPrompt         string
	activeModelProv    string
	draftRefs          map[string]ReferenceCandidate
	promptHistory      []string
	historyIdx         int
	historySavedDraft  string
	sessionDrafts      map[string]string
	lastPageIdentity   string
	recordedUsageTurns   map[string]bool
	onAttentionChange    func()
	initializing         bool
	lastCompactionTurnID atomic.Pointer[string]
	lastHandledFocusSeq        atomic.Int64
	lastHandledScrollBottomSeq atomic.Int64

	Turns                 *ui.Signal[[]*agent.TurnModel]
	Input                 *ui.Signal[string]
	Streaming             *ui.Signal[bool]
	Effort                *ui.Signal[agent.EffortLevel]
	Usage                 *ui.Signal[agent.UsageSnapshot]
	ActiveContextTokens   *ui.Signal[int]
	CacheWriteTokens      *ui.Signal[int]
	Settings              *ui.Signal[SettingsState]
	Trace                 *ui.Signal[TraceSnapshot]
	ActiveTab             *ui.Signal[int] // 0 = Chat, 1 = Settings
	MobilePreview         *ui.Signal[bool]
	DebugMode             *ui.Signal[bool]
	ModeLab               *ui.Signal[bool]
	SettingsPage          *ui.Signal[SettingsSection]
	MobileInDetail        *ui.Signal[bool]
	Sessions              *ui.Signal[[]SessionMeta]
	ActiveSessionID       *ui.Signal[string]
	ActiveSessionTitle    *ui.Signal[string]
	ActiveBranch          *ui.Signal[string]
	Branches              *ui.Signal[[]BranchOption]
	BranchLeaves          *ui.Signal[[]tx.BranchLeaf]
	Ledger                *ui.Signal[[]asternous.WorkspaceEntry]
	LedgerExpanded        *ui.Signal[bool]
	Attachments           *ui.Signal[[]PendingAttachment]
	AttachmentChips       *ui.Signal[[]agent.AttachmentChip]
	DraftRefTokens        *ui.Signal[[]ReferenceCandidate]
	SelectedModel         *ui.Signal[string]
	ModelPickerOpen       *ui.Signal[bool]
	AdvancedSettingsOpen  *ui.Signal[bool]
	ProbedModels          *ui.Signal[[]model.CatalogEntry]
	RecentModels          *ui.Signal[[]string]
	AuthVersion           *ui.Signal[int]
	Overlay               *ui.Signal[OverlayKind]
	OverlayHost           *ui.Signal[string]
	LoginTargetID         *ui.Signal[string]
	OverlayQuery          *ui.Signal[string]
	PendingSteerings      *ui.Signal[[]string]
	PendingFollowUps      *ui.Signal[[]string]
	LastError             *ui.Signal[*UIError]
	ErrorExpanded         *ui.Signal[bool]
	SlashOpen             *ui.Signal[bool]
	SlashMode             *ui.Signal[string] // "/" | "@"
	SlashQuery            *ui.Signal[string]
	SlashIndex            *ui.Signal[int]
	LearnedHints          *ui.Signal[map[string]int]
	Compactions           *ui.Signal[[]CompactionDivider]
	GlobalStatus          *ui.Signal[string]
	MCPConfigs            *ui.Signal[[]MCPServerEntry]
	ConnStatus            *ui.Signal[string]
	ConnLatencyMs         *ui.Signal[int64]
	ConnError             *ui.Signal[string]
	ActivePageContext     *ui.Signal[runtime.ActivePageContext]
	ContextDetached       *ui.Signal[bool]
	ContextPopoverOpen    *ui.Signal[bool]
	Subagents             *ui.Signal[[]SubagentRun]
	ActiveSubagentID      *ui.Signal[string]
	SubagentPanelExpanded *ui.Signal[bool]

	// ScrollState persists the chat message list scroll position across Drawer <-> TabChat
	// remounts and session switches; ScrollOffset optionally mirrors ManagedSession.ScrollOffset.
	ScrollState       *ui.ScrollState
	scrollStateOnce   sync.Once
	ScrollOffset      *ui.Signal[float32]
	FocusComposerSeq  *ui.Signal[int]
	ScrollToBottomSeq *ui.Signal[int]

	// RootOverlayMounted is set by host apps (e.g. AsterLab) that mount
	// RenderRootOverlays at the root window layer so RenderChat and
	// RenderSettings do not render duplicate or nested overlays.
	RootOverlayMounted bool
	// HideSessionHeader allows hosts rendering RenderSessionTabBar in their
	// drawer chrome to suppress the duplicate single-session header inside RenderChat.
	HideSessionHeader bool
	// OnRequestCloseHostSettings is invoked before opening a root overlay from
	// Settings so modals like /login float standalone without Settings behind them.
	OnRequestCloseHostSettings func()
	// OnOpenSettings is invoked by /settings so host apps (e.g. AsterLab) can open
	// their docked/modal AsterNous settings instead of flipping standalone ActiveTab.
	OnOpenSettings func()

	// PostFn optionally marshals async Signal mutations (e.g. from /compact or /handoff)
	// back onto the UI goroutine.
	PostFn func(func())

	// OnSaveDraft optionally persists per-session draft changes to host storage.
	OnSaveDraft func(sessionID, draft string)
	// DraftStoragePath optionally specifies a JSON file path for automatic draft persistence.
	DraftStoragePath string

	// VaultRoot optionally supplies the workspace root directory so local
	// relative image paths in Markdown resolve safely inside chatfence.
	VaultRoot string

	// Callbacks
	Hooks                  SessionHooks
	OnInsertAsterML        func(string)
	OnInsertAsterMLChecked func(string) bool
	OnTestConnection       func(SettingsState)
	OnSettingsMutated      func(SettingsState)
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
		turns:                 make(map[string]*agent.TurnModel),
		turnExt:               make(map[string]*TurnExt),
		sceneCards:            make(map[string]*vizui.SceneCardState),
		draftCards:            make(map[string]*DraftWidgetCardState),
		approvalArmedAt:       make(map[string]time.Time),
		approvalForced:        make(map[string]bool),
		resolvedApprovals:     make(map[string]bool),
		draftRefs:             make(map[string]ReferenceCandidate),
		historyIdx:            -1,
		sessionDrafts:         make(map[string]string),
		Turns:                 ui.NewSignalFunc[[]*agent.TurnModel](nil, nil),
		Input:                 ui.NewSignal(""),
		Streaming:             ui.NewSignal(false),
		Effort:                ui.NewSignal(def.Effort),
		Usage:                 ui.NewSignal(agent.UsageSnapshot{MaxToolSteps: def.MaxToolSteps}),
		ActiveContextTokens:   ui.NewSignal(0),
		CacheWriteTokens:      ui.NewSignal(0),
		Settings:              ui.NewSignal(def),
		Trace:                 ui.NewSignal(TraceSnapshot{}),
		ActiveTab:             ui.NewSignal(0),
		MobilePreview:         ui.NewSignal(false),
		DebugMode:             ui.NewSignal(false),
		ModeLab:               ui.NewSignal(def.ModeLabShield),
		SettingsPage:          ui.NewSignal(SectionModels),
		MobileInDetail:        ui.NewSignal(false),
		Sessions:              ui.NewSignalFunc[[]SessionMeta](nil, nil),
		ActiveSessionID:       ui.NewSignal("default"),
		ActiveSessionTitle:    ui.NewSignal(""),
		ActiveBranch:          ui.NewSignal(""),
		Branches:              ui.NewSignalFunc[[]BranchOption](nil, nil),
		BranchLeaves:          ui.NewSignalFunc[[]tx.BranchLeaf](nil, nil),
		Ledger:                ui.NewSignalFunc[[]asternous.WorkspaceEntry](nil, nil),
		LedgerExpanded:        ui.NewSignal(false),
		Attachments:           ui.NewSignalFunc[[]PendingAttachment](nil, nil),
		AttachmentChips:       ui.NewSignalFunc[[]agent.AttachmentChip](nil, nil),
		DraftRefTokens:        ui.NewSignalFunc[[]ReferenceCandidate](nil, nil),
		SelectedModel:         ui.NewSignal(def.ModelID),
		ModelPickerOpen:       ui.NewSignal(false),
		AdvancedSettingsOpen:  ui.NewSignal(false),
		ProbedModels:          ui.NewSignalFunc[[]model.CatalogEntry](nil, nil),
		RecentModels:          ui.NewSignalFunc[[]string]([]string{def.ModelID}, nil),
		AuthVersion:           ui.NewSignal(0),
		Overlay:               ui.NewSignal(OverlayNone),
		OverlayHost:           ui.NewSignal(""),
		LoginTargetID:         ui.NewSignal(""),
		OverlayQuery:          ui.NewSignal(""),
		PendingSteerings:      ui.NewSignalFunc[[]string](nil, nil),
		PendingFollowUps:      ui.NewSignalFunc[[]string](nil, nil),
		LastError:             ui.NewSignal[*UIError](nil),
		ErrorExpanded:         ui.NewSignal(false),
		SlashOpen:             ui.NewSignal(false),
		SlashMode:             ui.NewSignal(""),
		SlashQuery:            ui.NewSignal(""),
		SlashIndex:            ui.NewSignal(0),
		LearnedHints:          ui.NewSignalFunc[map[string]int](map[string]int{}, nil),
		Compactions:           ui.NewSignalFunc[[]CompactionDivider](nil, nil),
		GlobalStatus:          ui.NewSignal(""),
		MCPConfigs:            ui.NewSignalFunc[[]MCPServerEntry](nil, nil),
		ConnStatus:            ui.NewSignal(""),
		ConnLatencyMs:         ui.NewSignal[int64](0),
		ConnError:             ui.NewSignal(""),
		ActivePageContext:     ui.NewSignalFunc(runtime.ActivePageContext{}, nil),
		ContextDetached:       ui.NewSignal(false),
		ContextPopoverOpen:    ui.NewSignal(false),
		Subagents:             ui.NewSignalFunc[[]SubagentRun](nil, nil),
		ActiveSubagentID:      ui.NewSignal(""),
		SubagentPanelExpanded: ui.NewSignal(false),
		ScrollState:           ui.NewScrollState(),
		FocusComposerSeq:      ui.NewSignal(0),
		ScrollToBottomSeq:     ui.NewSignal(0),
	}
	return s
}

// setStoreSignal writes v into *dst, replacing the signal directly while s is
// initializing (before any reactive view has observed s) so lazy store creation
// inside a MyGo render pass triggers zero OwnedWrites.
func setStoreSignal[T comparable](s *ChatStore, dst **ui.Signal[T], v T) {
	if dst == nil {
		return
	}
	if s != nil && s.initializing {
		*dst = ui.NewSignal(v)
		return
	}
	if *dst != nil {
		if (*dst).Peek() == v {
			return
		}
		(*dst).Set(v)
	}
}

func setStoreSignalFunc[T any](s *ChatStore, dst **ui.Signal[T], v T) {
	if dst == nil {
		return
	}
	if s != nil && s.initializing {
		*dst = ui.NewSignalFunc(v, nil)
		return
	}
	if *dst != nil {
		(*dst).Set(v)
	}
}

// ChatScrollState returns the store's persistent ScrollState without acquiring s.mu
// (safe to call from synchronous reactive flushes triggered inside syncTurnsLocked).
func (s *ChatStore) ChatScrollState() *ui.ScrollState {
	if s == nil {
		return nil
	}
	if s.ScrollState != nil {
		return s.ScrollState
	}
	s.scrollStateOnce.Do(func() {
		if s.ScrollState == nil {
			s.ScrollState = ui.NewScrollState()
		}
	})
	return s.ScrollState
}

func (s *ChatStore) ensureTurnExtLocked(turnID string) *TurnExt {
	if s.turnExt == nil {
		s.turnExt = make(map[string]*TurnExt)
	}
	if ext, ok := s.turnExt[turnID]; ok {
		return ext
	}
	ext := &TurnExt{
		EntryIDSig:        ui.NewSignal(""),
		ToolMeta:          make(map[string]ToolCallMeta),
		PreToolNarrations: ui.NewSignalFunc[[]string](nil, nil),
		Subagents:         ui.NewSignalFunc[[]SubagentStatus](nil, nil),
		Compactions:       ui.NewSignalFunc[[]CompactionDivider](nil, nil),
		Artifacts:         ui.NewSignalFunc[[]chatfence.MediaArtifact](nil, nil),
		AskAnswers:        ui.NewSignalFunc[[]AskUserEcho](nil, nil),
		Cancelled:         ui.NewSignal(false),
		StartedAt:         time.Now(),
		ThinkingMs:        ui.NewSignal[int64](0),
		TxSummary:         ui.NewSignal(""),
		TxDiff:            ui.NewSignal(""),
		Telemetry:         ui.NewSignalFunc(TurnTelemetry{}, nil),
	}
	s.turnExt[turnID] = ext
	return ext
}

// setTurnEntryIDLocked keeps both EntryID and its reactive signal in sync.
func setTurnEntryIDLocked(ext *TurnExt, entryID string) {
	if ext == nil || strings.TrimSpace(entryID) == "" {
		return
	}
	ext.EntryID = entryID
	if ext.EntryIDSig != nil {
		ext.EntryIDSig.Set(entryID)
	}
}

// setTurnEntryIDInitLocked sets EntryID on a brand-new, unobserved TurnExt
// without invoking Signal.Set so JSONL hydration inside a render pass emits zero OwnedWrites.
func setTurnEntryIDInitLocked(ext *TurnExt, entryID string) {
	if ext == nil || strings.TrimSpace(entryID) == "" {
		return
	}
	ext.EntryID = entryID
	ext.EntryIDSig = ui.NewSignal(entryID)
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

// estimateCompactionTokens computes a realistic post-compaction active context
// token seed from ev.OutputTokens (when provided) or the compaction summary text.
func estimateCompactionTokens(summary string, outputTokens int) int {
	if outputTokens > 0 {
		return outputTokens
	}
	trimmed := strings.TrimSpace(summary)
	if trimmed == "" {
		return 0
	}
	est := utf8.RuneCountInString(trimmed) / 2
	if est < 1 {
		est = 1
	}
	return est
}

func (s *ChatStore) setLastCompactionTurnID(id string) {
	if id == "" {
		s.lastCompactionTurnID.Store(nil)
		return
	}
	v := id
	s.lastCompactionTurnID.Store(&v)
}

func (s *ChatStore) getLastCompactionTurnID() string {
	if p := s.lastCompactionTurnID.Load(); p != nil {
		return *p
	}
	return ""
}

// EstimateSessionTokens returns the active context occupancy (latest
// non-aborted API step's input+output tokens), falling back to a local tail
// character estimate ONLY before the first API usage report or right after
// /compact — strictly scanning turns AFTER the latest CompactionDivider and
// NEVER summing pre-compaction scrollback or cumulative billing tokens!
// Note: must remain completely lock-free because reactive memos (e.g.
// renderTopEdgeContextMeter) invoke it synchronously inside Signal.Set flushes
// while ChatStore methods still hold s.mu.
func (s *ChatStore) EstimateSessionTokens() int {
	if s.ActiveContextTokens != nil {
		if active := s.ActiveContextTokens.Peek(); active > 0 {
			return active
		}
	}
	turns := s.Turns.Peek()
	startIdx := 0
	if compTurnID := s.getLastCompactionTurnID(); compTurnID != "" {
		for i := len(turns) - 1; i >= 0; i-- {
			if turns[i] != nil && turns[i].ID == compTurnID {
				startIdx = i + 1
				break
			}
		}
	}
	chars := 0
	for _, tm := range turns[startIdx:] {
		if tm == nil {
			continue
		}
		chars += utf8.RuneCountInString(tm.Text.Peek())
		chars += utf8.RuneCountInString(tm.Thinking.Peek())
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

// ContextFraction returns [0, 1] active context occupancy against the active model's real window.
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

// SuggestCompactContextRatio is the minimum active context occupancy ratio
// required before showing the composer's "建议压缩" prompt (never triggered
// by per-turn tool-step budget warnings at 3%-4% context).
const SuggestCompactContextRatio float32 = 0.72

// ShouldSuggestCompact reports whether active context occupancy is genuinely
// high enough (>= 72%) to suggest manual compaction.
func (s *ChatStore) ShouldSuggestCompact() bool {
	if s == nil {
		return false
	}
	return s.ContextFraction() >= SuggestCompactContextRatio
}

func outputReserveForWindow(cw int) int {
	switch {
	case cw <= 0:
		return 0
	case cw >= 64000:
		return 16384
	case cw >= 16000:
		return 4096
	default:
		return cw / 4
	}
}

// EffectiveCompactThresholdPct returns Alma's effective auto-compaction threshold
// percentage: min(userThresholdPct, floor((window - outputReserve) / window * 100)).
func (s *ChatStore) EffectiveCompactThresholdPct() float32 {
	cw := s.ContextWindow()
	if cw <= 0 {
		return 80
	}
	userPct := 80
	if thresh := s.AutoCompactThresholdTokens(); thresh > 0 {
		userPct = int(float64(thresh) / float64(cw) * 100.0)
	}
	reserve := outputReserveForWindow(cw)
	reservePct := int(float64(cw-reserve) / float64(cw) * 100.0)
	eff := userPct
	if reservePct > 0 && reservePct < eff {
		eff = reservePct
	}
	if eff < 5 {
		eff = 5
	}
	if eff > 98 {
		eff = 98
	}
	return float32(eff)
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
	setStoreSignal(s, &s.Input, draft)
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
	badge, headline, details := humanizeRuntimeError(code, trimmed)
	s.mu.Lock()
	retry := s.lastPrompt
	s.mu.Unlock()
	s.LastError.Set(&UIError{
		Code:        badge,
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

// MarkApprovalResolved records interruptID as permanently resolved in this
// session so late EventApprovalRequired / HydratePending calls never resurrect
// a stale approval or ForceApproval banner.
func (s *ChatStore) MarkApprovalResolved(interruptID string) {
	id := strings.TrimSpace(interruptID)
	if s == nil || id == "" {
		return
	}
	s.approvalMetaMu.Lock()
	if s.resolvedApprovals == nil {
		s.resolvedApprovals = make(map[string]bool)
	}
	s.resolvedApprovals[id] = true
	delete(s.approvalArmedAt, id)
	delete(s.approvalForced, id)
	s.approvalMetaMu.Unlock()
}

// IsApprovalResolved reports whether interruptID was already decided in this session.
func (s *ChatStore) IsApprovalResolved(interruptID string) bool {
	id := strings.TrimSpace(interruptID)
	if s == nil || id == "" {
		return false
	}
	s.approvalMetaMu.Lock()
	resolved := s.resolvedApprovals[id]
	s.approvalMetaMu.Unlock()
	return resolved
}

func (s *ChatStore) resetApprovalMeta() {
	if s == nil {
		return
	}
	s.approvalMetaMu.Lock()
	s.approvalArmedAt = make(map[string]time.Time)
	s.approvalForced = make(map[string]bool)
	s.resolvedApprovals = make(map[string]bool)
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

// isProtocolDocWriteURI reports whether uri targets a formal .md protocol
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
		return strings.HasSuffix(path, ".md")
	}
	if strings.Contains(u, "://") {
		return false
	}
	if idx := strings.IndexAny(u, "?#"); idx >= 0 {
		u = u[:idx]
	}
	return strings.HasSuffix(u, ".md")
}

// RecordTurnUsage accumulates cumulative billing token & prompt-cache stats
// while updating ActiveContextTokens to the latest turn's occupancy (never summing).
func (s *ChatStore) RecordTurnUsage(inputTokens, cachedTokens, outputTokens int) {
	u := s.Usage.Peek()
	u.InputTokens += inputTokens
	u.CachedTokens += cachedTokens
	u.OutputTokens += outputTokens
	s.Usage.Set(u)
	if s.ActiveContextTokens != nil && inputTokens+outputTokens > 0 {
		s.ActiveContextTokens.Set(inputTokens + outputTokens)
	}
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
	if s.IsApprovalResolved(req.InterruptID) {
		return
	}
	s.armApprovalIfUnset(req.InterruptID)
	if req.ForceApproval {
		s.SetApprovalForced(req.InterruptID, true)
	}
	var needAttention bool
	defer func() {
		if needAttention {
			s.notifyAttention()
		}
	}()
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
			needAttention = true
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
			needAttention = true
			return
		}
	}

	// 3. Cross-process recovery (no live turn exists yet).
	tm := s.ensureAssistantTurnLocked("restored-approval")
	tm.Done.Set(true)
	tm.Status.Set(agent.StatusWaiting)
	tm.Approval.Set(spec)
	s.Streaming.Set(false)
	needAttention = true
}

func (s *ChatStore) clearApprovalLocked(interruptID string) bool {
	want := strings.TrimSpace(interruptID)
	if want != "" {
		s.MarkApprovalResolved(want)
	}
	cleared := false
	for _, id := range s.turnOrd {
		tm := s.turns[id]
		if tm == nil {
			continue
		}
		if ap := tm.Approval.Peek(); ap != nil && (want == "" || ap.InterruptID == want) {
			if ap.InterruptID != "" {
				s.MarkApprovalResolved(ap.InterruptID)
			}
			tm.Approval.Set(nil)
			if tm.Status.Peek() == agent.StatusWaiting {
				tm.Status.Set(agent.StatusCompleted)
			}
			cleared = true
		}
	}
	return cleared
}

// ClearApproval removes the pending approval card on a turn after user decision
// (or all pending approvals when interruptID is empty) and marks it resolved.
func (s *ChatStore) ClearApproval(interruptID string) {
	s.mu.Lock()
	s.clearApprovalLocked(interruptID)
	fn := s.onAttentionChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// ClearAllApprovals unconditionally clears any lingering pending approval banner
// across all turns (called on EventTurnCompleted and clean finishTurn).
func (s *ChatStore) ClearAllApprovals() {
	s.ClearApproval("")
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

const maxComposerFileBytes = 20 << 20 // 20 MiB guard for dropped/attached files

// AddFileAttachment reads a local file (image, PDF, CSV, Markdown .md, text) and
// stages it as a PendingAttachment with image dimensions when applicable.
func (s *ChatStore) AddFileAttachment(path string) error {
	p := strings.TrimSpace(path)
	if p == "" {
		return fmt.Errorf("文件路径为空")
	}
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("暂不支持直接附加文件夹")
	}
	if info.Size() > maxComposerFileBytes {
		return fmt.Errorf("附件超过 20 MB 上限")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	ext := strings.ToLower(filepath.Ext(p))
	mimeType := mime.TypeByExtension(ext)
	kind := "file"
	var w, h int
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		kind = "image"
		if mimeType == "" {
			mimeType = "image/" + strings.TrimPrefix(ext, ".")
			if ext == ".jpg" {
				mimeType = "image/jpeg"
			}
		}
		if cfg, _, derr := image.DecodeConfig(bytes.NewReader(data)); derr == nil {
			w, h = cfg.Width, cfg.Height
		}
	case ".pdf":
		kind = "pdf"
		if mimeType == "" {
			mimeType = "application/pdf"
		}
	default:
		if mimeType == "" {
			mimeType = "text/plain"
		}
	}
	s.AddAttachment(PendingAttachment{
		Name:     filepath.Base(p),
		Path:     p,
		Kind:     kind,
		MIMEType: mimeType,
		Data:     data,
		Width:    w,
		Height:   h,
	})
	return nil
}

// AddImageAttachment stages an in-memory image (e.g. clipboard screenshot paste)
// with auto-detected dimensions when w or h <= 0.
func (s *ChatStore) AddImageAttachment(name, mimeType string, data []byte, w, h int) {
	if len(data) == 0 {
		return
	}
	if strings.TrimSpace(name) == "" {
		name = fmt.Sprintf("剪贴板图片-%s.png", time.Now().Format("150405"))
	}
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "image/png"
	}
	if w <= 0 || h <= 0 {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			w, h = cfg.Width, cfg.Height
		}
	}
	s.AddAttachment(PendingAttachment{
		Name:     name,
		Kind:     "image",
		MIMEType: mimeType,
		Data:     append([]byte(nil), data...),
		Width:    w,
		Height:   h,
	})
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

// MarshalUI executes fn on the UI goroutine via PostFn or ui.Current().Post
// when available, falling back to direct execution in headless tests.
func (s *ChatStore) MarshalUI(fn func()) {
	if fn == nil {
		return
	}
	if s != nil && s.PostFn != nil {
		s.PostFn(fn)
		return
	}
	if c := tryCurrentUIContext(); c != nil {
		c.Post(fn)
		return
	}
	fn()
}

func (s *ChatStore) notifyAttention() {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn := s.onAttentionChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// HasPendingApproval reports whether any turn currently awaits user confirmation or ask_user.
func (s *ChatStore) HasPendingApproval() bool {
	if s == nil || s.Turns == nil {
		return false
	}
	for _, tm := range s.Turns.Peek() {
		if tm != nil && tm.Approval != nil && tm.Approval.Peek() != nil {
			return true
		}
	}
	return false
}

// HasActiveSubagents reports whether any delegated subagent is still running.
func (s *ChatStore) HasActiveSubagents() bool {
	if s == nil || s.Subagents == nil {
		return false
	}
	for _, sub := range s.Subagents.Peek() {
		if !sub.Done {
			return true
		}
	}
	return false
}

// AutoCompactThresholdTokens returns the active model's real auto-compaction
// token threshold from pkg/model.DefaultModelProfile (defaults to 80% of window).
func (s *ChatStore) AutoCompactThresholdTokens() int {
	if s == nil {
		return 0
	}
	st := s.Settings.Peek()
	modelID := s.SelectedModel.Peek()
	if modelID == "" {
		modelID = st.ModelID
	}
	cw := s.ContextWindow()
	prof := asternous.DefaultModelProfile(st.Dialect, modelID)
	if prof.CompactThresholdTokens > 0 && prof.CompactThresholdTokens <= cw {
		return prof.CompactThresholdTokens
	}
	if cw <= 0 {
		return 0
	}
	return int(float64(cw) * 0.80)
}

// RecordTurnTelemetry records full per-turn telemetry (including CostUSD,
// FirstTokenMs, DurationMs, CacheWriteTokens, and computed TPS) and updates
// session-level usage without double counting.
func (s *ChatStore) RecordTurnTelemetry(turnID string, tel TurnTelemetry) {
	if s == nil {
		return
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
	s.mu.Lock()
	var ext *TurnExt
	if turnID != "" {
		ext = s.ensureTurnExtLocked(turnID)
	} else {
		for i := len(s.turnOrd) - 1; i >= 0; i-- {
			if tm := s.turns[s.turnOrd[i]]; tm != nil && !tm.Mine {
				ext = s.ensureTurnExtLocked(tm.ID)
				break
			}
		}
	}
	alreadyRecorded := false
	if s.recordedUsageTurns == nil {
		s.recordedUsageTurns = make(map[string]bool)
	}
	if turnID != "" && s.recordedUsageTurns[turnID] {
		alreadyRecorded = true
	}
	if ext != nil {
		if ext.usageRecorded {
			alreadyRecorded = true
		}
		if tel.InputTokens > 0 || tel.OutputTokens > 0 || tel.CostUSD > 0 || tel.CacheReadTokens > 0 || tel.CacheWriteTokens > 0 {
			ext.usageRecorded = true
			if turnID != "" {
				s.recordedUsageTurns[turnID] = true
			}
		}
		if ext.Telemetry != nil {
			prev := ext.Telemetry.Peek()
			merged := tel
			if merged.ModelID == "" {
				merged.ModelID = prev.ModelID
			}
			if merged.InputTokens == 0 {
				merged.InputTokens = prev.InputTokens
			}
			if merged.OutputTokens == 0 {
				merged.OutputTokens = prev.OutputTokens
			}
			if merged.CacheReadTokens == 0 {
				merged.CacheReadTokens = prev.CacheReadTokens
			}
			if merged.CacheWriteTokens == 0 {
				merged.CacheWriteTokens = prev.CacheWriteTokens
			}
			if merged.ContextTokens == 0 {
				merged.ContextTokens = prev.ContextTokens
			}
			if merged.CostUSD == 0 {
				merged.CostUSD = prev.CostUSD
			}
			if merged.FirstTokenMs == 0 {
				merged.FirstTokenMs = prev.FirstTokenMs
			}
			if merged.DurationMs == 0 {
				merged.DurationMs = prev.DurationMs
			}
			if merged.OutputTokens > 0 {
				genMs := merged.DurationMs - merged.FirstTokenMs
				if genMs <= 0 {
					genMs = merged.DurationMs
				}
				if genMs > 0 {
					merged.TPS = float64(merged.OutputTokens) / (float64(genMs) / 1000.0)
				}
			}
			ext.Telemetry.Set(merged)
		}
	}
	s.mu.Unlock()

	if s.ActiveContextTokens != nil {
		if tel.ContextTokens > 0 {
			s.ActiveContextTokens.Set(tel.ContextTokens)
		} else if !alreadyRecorded && tel.InputTokens+tel.OutputTokens > 0 {
			s.ActiveContextTokens.Set(tel.InputTokens + tel.OutputTokens)
		}
	}
	if !alreadyRecorded && (tel.InputTokens > 0 || tel.CacheReadTokens > 0 || tel.OutputTokens > 0 || tel.CostUSD > 0 || tel.CacheWriteTokens > 0) {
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

func pageContextIdentity(page runtime.ActivePageContext) string {
	return strings.TrimSpace(page.PageKind) + "|" + strings.TrimSpace(page.PageTitle) + "|" + strings.TrimSpace(page.DocPath)
}

// SetActivePageContext updates the active AsterLab page context shown in the
// calm Context Pill above the composer. Switching to a different page
// automatically re-attaches context if the user previously clicked ×.
func (s *ChatStore) SetActivePageContext(page runtime.ActivePageContext) {
	if s == nil || s.ActivePageContext == nil {
		return
	}
	ident := pageContextIdentity(page)
	s.mu.Lock()
	changed := ident != s.lastPageIdentity
	s.lastPageIdentity = ident
	s.mu.Unlock()

	setStoreSignalFunc(s, &s.ActivePageContext, page)
	if changed && s.ContextDetached != nil {
		setStoreSignal(s, &s.ContextDetached, false)
	}
}

// DetachPageContext detaches the active page context for subsequent turns until
// the user switches pages or re-attaches manually.
func (s *ChatStore) DetachPageContext() {
	if s != nil && s.ContextDetached != nil {
		s.ContextDetached.Set(true)
	}
}

// ReattachPageContext re-enables active page context injection.
func (s *ChatStore) ReattachPageContext() {
	if s != nil && s.ContextDetached != nil {
		s.ContextDetached.Set(false)
	}
}

// EffectiveActivePageContext returns the active page context if attached, or
// a zero ActivePageContext when detached.
func (s *ChatStore) EffectiveActivePageContext() runtime.ActivePageContext {
	if s == nil || s.ActivePageContext == nil {
		return runtime.ActivePageContext{}
	}
	if s.ContextDetached != nil && s.ContextDetached.Peek() {
		return runtime.ActivePageContext{}
	}
	return s.ActivePageContext.Peek()
}

// FocusComposer requests focus on the active composer input box (both when
// already mounted and on initial mount after opening the drawer/sheet).
func (s *ChatStore) FocusComposer() {
	if s == nil || s.FocusComposerSeq == nil {
		return
	}
	s.FocusComposerSeq.Set(s.FocusComposerSeq.Peek() + 1)
}

// RequestScrollToBottom requests the chat feed to scroll cleanly to its bottom
// clearance (e.g. after collapsing TabChat -> Drawer, switching sessions, or
// opening the Mobile Sheet).
func (s *ChatStore) RequestScrollToBottom() {
	if s == nil || s.ScrollToBottomSeq == nil {
		return
	}
	s.ScrollToBottomSeq.Set(s.ScrollToBottomSeq.Peek() + 1)
}

// CanInsertIntoActiveNote reports whether the active host tab is an editable
// Markdown experiment note (.md) safe to receive "插入当前笔记" writes.
// Read-only previews (.csv/.tsv/.pdf/.png), Gallery, Pantry, Calendar, Home,
// KRT, and Settings return false so non-note files are never corrupted.
func (s *ChatStore) CanInsertIntoActiveNote() bool {
	if s == nil || s.ActivePageContext == nil {
		return true
	}
	page := s.ActivePageContext.Peek()
	if page.IsZero() {
		// Standalone AsterNous or unit tests without ActivePageContext wired.
		return true
	}
	kind := strings.ToLower(strings.TrimSpace(page.PageKind))
	switch kind {
	case "", "editor", "doc", "run":
		// Allowed only if the target file (when known) is a Markdown note.
	default:
		return false
	}
	if docPath := strings.TrimSpace(page.DocPath); docPath != "" {
		return strings.EqualFold(filepath.Ext(docPath), ".md")
	}
	if len(page.SelectedURIs) == 1 && strings.HasPrefix(strings.ToLower(page.SelectedURIs[0]), "vault://") {
		raw := strings.TrimPrefix(page.SelectedURIs[0], "vault://")
		return strings.EqualFold(filepath.Ext(raw), ".md")
	}
	return kind == "editor" || kind == "doc" || kind == "run"
}

// formatContextPercent formats active context utilization so small non-zero
// usage on 1M-window models (e.g. 5,000 / 1,048,576 = 0.48%) never falsely
// truncates to "0%".
func formatContextPercent(frac float32, usedTokens int) string {
	if usedTokens <= 0 || frac <= 0 {
		return "0%"
	}
	pct := float64(frac) * 100.0
	if pct >= 1.0 {
		return fmt.Sprintf("%d%%", int(pct))
	}
	if pct >= 0.95 {
		return "1%"
	}
	if pct >= 0.1 {
		return fmt.Sprintf("%.1f%%", pct)
	}
	return "<0.1%"
}

// StageDraftRef stages a canonical reference chip in DraftRefTokens without
// injecting raw "@Label" text into Input (used by host actions like
// SendFileToNous so the filename isn't visually repeated across chips and text).
func (s *ChatStore) StageDraftRef(cand ReferenceCandidate) {
	if s == nil {
		return
	}
	label := strings.TrimSpace(cand.Label)
	uri := strings.TrimSpace(cand.URI)
	if label == "" || uri == "" {
		return
	}
	token := "@" + label
	s.mu.Lock()
	if s.draftRefs == nil {
		s.draftRefs = make(map[string]ReferenceCandidate)
	}
	cand.Label = label
	cand.URI = uri
	s.draftRefs[token] = cand
	s.syncDraftRefsLocked()
	s.mu.Unlock()
}

// InsertAtReference inserts a calm inline @Label reference token into Input
// and registers its canonical URI in the per-draft reference map so Send
// materializes @[Label](uri) for backend ResolveInlineURIReferences.
func (s *ChatStore) InsertAtReference(cand ReferenceCandidate) {
	if s == nil || strings.TrimSpace(cand.Label) == "" {
		return
	}
	label := strings.TrimSpace(cand.Label)
	uri := strings.TrimSpace(cand.URI)
	token := "@" + label

	cur := s.Input.Peek()
	if idx := strings.LastIndex(cur, "@"); idx >= 0 && !strings.ContainsAny(cur[idx:], " \t\n\r") {
		s.Input.Set(cur[:idx] + token + " ")
	} else if cur == "" || strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\n") {
		s.Input.Set(cur + token + " ")
	} else {
		s.Input.Set(cur + " " + token + " ")
	}

	if uri != "" {
		s.mu.Lock()
		if s.draftRefs == nil {
			s.draftRefs = make(map[string]ReferenceCandidate)
		}
		cand.Label = label
		cand.URI = uri
		s.draftRefs[token] = cand
		s.syncDraftRefsLocked()
		s.mu.Unlock()
	}
}

// RemoveDraftRef removes an @Label reference token from the draft map and text.
func (s *ChatStore) RemoveDraftRef(label string) {
	if s == nil {
		return
	}
	token := "@" + strings.TrimSpace(strings.TrimPrefix(label, "@"))
	s.mu.Lock()
	delete(s.draftRefs, token)
	s.syncDraftRefsLocked()
	s.mu.Unlock()

	cur := s.Input.Peek()
	cleaned := strings.ReplaceAll(cur, token+" ", "")
	cleaned = strings.ReplaceAll(cleaned, token, "")
	if cleaned != cur {
		s.Input.Set(cleaned)
	}
}

// ClearDraftRefs clears all staged @ reference tokens for the active draft.
func (s *ChatStore) ClearDraftRefs() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.draftRefs = make(map[string]ReferenceCandidate)
	s.syncDraftRefsLocked()
	s.mu.Unlock()
}

func (s *ChatStore) syncDraftRefsLocked() {
	if s.DraftRefTokens == nil {
		return
	}
	if len(s.draftRefs) == 0 {
		setStoreSignalFunc(s, &s.DraftRefTokens, nil)
		return
	}
	list := make([]ReferenceCandidate, 0, len(s.draftRefs))
	for _, rc := range s.draftRefs {
		list = append(list, rc)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Label < list[j].Label })
	setStoreSignalFunc(s, &s.DraftRefTokens, list)
}

// MaterializePromptWithRefs rewrites inline @Label tokens backed by the
// per-draft reference map into canonical @[Label](uri) tokens (and prepends any
// staged chip refs not written inline) so backend ResolveInlineURIReferences
// resolves them natively via ReadWorkspace.
func (s *ChatStore) MaterializePromptWithRefs(raw string) string {
	if s == nil {
		return raw
	}
	s.mu.Lock()
	if len(s.draftRefs) == 0 {
		s.mu.Unlock()
		return raw
	}
	refs := make([]ReferenceCandidate, 0, len(s.draftRefs))
	for _, rc := range s.draftRefs {
		if rc.Label != "" && rc.URI != "" {
			refs = append(refs, rc)
		}
	}
	s.mu.Unlock()

	// Longest labels first so "@MTT-Assay-2" is replaced before "@MTT".
	sort.Slice(refs, func(i, j int) bool {
		if len([]rune(refs[i].Label)) != len([]rune(refs[j].Label)) {
			return len([]rune(refs[i].Label)) > len([]rune(refs[j].Label))
		}
		return refs[i].Label < refs[j].Label
	})
	out := raw
	var stagedPrefix []string
	for _, rc := range refs {
		needle := "@" + rc.Label
		canonical := fmt.Sprintf("@[%s](%s)", rc.Label, rc.URI)
		if strings.Contains(out, canonical) {
			continue
		}
		replaced := replaceAtTokenOutsideCanonical(out, needle, canonical)
		if replaced != out {
			out = replaced
			continue
		}
		stagedPrefix = append(stagedPrefix, canonical)
	}
	if len(stagedPrefix) > 0 {
		prefix := strings.Join(stagedPrefix, " ")
		if strings.TrimSpace(out) == "" {
			return prefix
		}
		return prefix + " " + out
	}
	return out
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

func isAtTokenLeftBoundary(r rune) bool {
	if unicode.IsSpace(r) || isCJKRune(r) {
		return true
	}
	return strings.ContainsRune(",，。、；;：:（(【[「『《〈\"'—–-/?!？！", r)
}

func isAtTokenRightBoundary(nextR, lastNeedleR rune) bool {
	if unicode.IsSpace(nextR) {
		return true
	}
	if strings.ContainsRune(",，。、；;：:）)】]」』》〉?!？！\"'/", nextR) {
		return true
	}
	// Allow ASCII-ending tokens (e.g. @PBS or @plate.csv) followed directly by CJK prose (e.g. @PBS的浓度).
	if isCJKRune(nextR) && lastNeedleR < utf8.RuneSelf && !isCJKRune(lastNeedleR) {
		return true
	}
	return false
}

func replaceAtTokenOutsideCanonical(text, needle, replacement string) string {
	if needle == "" || !strings.Contains(text, needle) {
		return text
	}
	lastNeedleR, _ := utf8.DecodeLastRuneInString(needle)
	var b strings.Builder
	i := 0
	for i < len(text) {
		idx := strings.Index(text[i:], needle)
		if idx < 0 {
			b.WriteString(text[i:])
			break
		}
		pos := i + idx
		// Avoid rewriting if already inside @[...](...).
		if pos > 0 && text[pos-1] == '[' {
			b.WriteString(text[i : pos+len(needle)])
			i = pos + len(needle)
			continue
		}
		// Ensure left boundary is start-of-string, whitespace, punctuation, or CJK (UTF-8 rune-safe).
		leftOK := pos == 0
		if !leftOK {
			prevR, _ := utf8.DecodeLastRuneInString(text[:pos])
			leftOK = isAtTokenLeftBoundary(prevR)
		}
		endPos := pos + len(needle)
		rightOK := endPos >= len(text)
		if !rightOK {
			nextR, _ := utf8.DecodeRuneInString(text[endPos:])
			rightOK = isAtTokenRightBoundary(nextR, lastNeedleR)
		}
		if leftOK && rightOK {
			b.WriteString(text[i:pos])
			b.WriteString(replacement)
			i = endPos
			continue
		}
		_, sz := utf8.DecodeRuneInString(text[pos:])
		if sz <= 0 {
			sz = 1
		}
		b.WriteString(text[i : pos+sz])
		i = pos + sz
	}
	return b.String()
}

// RecordPromptHistory records a submitted user prompt for ↑/↓ recall.
func (s *ChatStore) RecordPromptHistory(prompt string) {
	if s == nil {
		return
	}
	p := strings.TrimSpace(prompt)
	if p == "" {
		return
	}
	s.mu.Lock()
	if len(s.promptHistory) == 0 || s.promptHistory[len(s.promptHistory)-1] != p {
		s.promptHistory = append(s.promptHistory, p)
		const maxHistory = 100
		if len(s.promptHistory) > maxHistory {
			s.promptHistory = append([]string(nil), s.promptHistory[len(s.promptHistory)-maxHistory:]...)
		}
	}
	s.historyIdx = -1
	s.historySavedDraft = ""
	s.mu.Unlock()
}

// ResetPromptHistoryNav exits ↑/↓ history browsing mode when the user edits text.
func (s *ChatStore) ResetPromptHistoryNav() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.historyIdx = -1
	s.mu.Unlock()
}

// IsNavigatingHistory reports whether the composer is currently stepping through prompt history.
func (s *ChatStore) IsNavigatingHistory() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	active := s.historyIdx >= 0
	s.mu.Unlock()
	return active
}

// NavigatePromptHistory steps backward (delta < 0, ↑) or forward (delta > 0, ↓)
// through previously submitted prompts and updates Input.
func (s *ChatStore) NavigatePromptHistory(delta int) (string, bool) {
	if s == nil || delta == 0 {
		return "", false
	}
	s.mu.Lock()
	n := len(s.promptHistory)
	if n == 0 {
		s.mu.Unlock()
		return "", false
	}
	var nextText string
	if delta < 0 {
		if s.historyIdx == -1 {
			s.historySavedDraft = s.Input.Peek()
			s.historyIdx = n - 1
		} else if s.historyIdx > 0 {
			s.historyIdx--
		}
		nextText = s.promptHistory[s.historyIdx]
	} else {
		if s.historyIdx == -1 {
			s.mu.Unlock()
			return "", false
		}
		if s.historyIdx >= n-1 {
			s.historyIdx = -1
			nextText = s.historySavedDraft
			s.historySavedDraft = ""
		} else {
			s.historyIdx++
			nextText = s.promptHistory[s.historyIdx]
		}
	}
	s.mu.Unlock()
	s.Input.Set(nextText)
	return nextText, true
}

var draftStorageMu sync.Mutex

// SaveSessionDraft persists the current draft for sessionID in memory (and
// optionally via OnSaveDraft or DraftStoragePath using an atomic read-merge-write
// so concurrent multi-session tabs never clobber other sessions' drafts).
func (s *ChatStore) SaveSessionDraft(sessionID, draft string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" && s.ActiveSessionID != nil {
		sid = s.ActiveSessionID.Peek()
	}
	if sid == "" {
		sid = "default"
	}
	s.mu.Lock()
	if s.sessionDrafts == nil {
		s.sessionDrafts = make(map[string]string)
	}
	if draft == "" {
		delete(s.sessionDrafts, sid)
	} else {
		s.sessionDrafts[sid] = draft
	}
	onSave := s.OnSaveDraft
	diskPath := strings.TrimSpace(s.DraftStoragePath)
	s.mu.Unlock()

	if onSave != nil {
		onSave(sid, draft)
	}
	if diskPath != "" {
		draftStorageMu.Lock()
		defer draftStorageMu.Unlock()
		merged := make(map[string]string)
		if b, err := os.ReadFile(diskPath); err == nil {
			var existing map[string]string
			if json.Unmarshal(b, &existing) == nil && existing != nil {
				for k, v := range existing {
					merged[k] = v
				}
			}
		}
		if draft == "" {
			delete(merged, sid)
		} else {
			merged[sid] = draft
		}
		dir := filepath.Dir(diskPath)
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if b, err := json.MarshalIndent(merged, "", "  "); err == nil {
				tmp, err := os.CreateTemp(dir, ".nous_drafts_*.tmp")
				if err == nil {
					tmpName := tmp.Name()
					_, werr := tmp.Write(b)
					cerr := tmp.Close()
					if werr == nil && cerr == nil {
						_ = os.Chmod(tmpName, 0o600)
						if rerr := os.Rename(tmpName, diskPath); rerr != nil {
							_ = os.Remove(tmpName)
							_ = os.WriteFile(diskPath, b, 0o600)
						}
					} else {
						_ = os.Remove(tmpName)
					}
				} else {
					_ = os.WriteFile(diskPath, b, 0o600)
				}
			}
		}
	}
}

// LoadSessionDraft returns the saved draft for sessionID (loading from
// DraftStoragePath lazily if configured).
func (s *ChatStore) LoadSessionDraft(sessionID string) string {
	if s == nil {
		return ""
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	s.mu.Lock()
	diskPath := strings.TrimSpace(s.DraftStoragePath)
	draft, ok := s.sessionDrafts[sid]
	s.mu.Unlock()
	if !ok && diskPath != "" {
		draftStorageMu.Lock()
		b, err := os.ReadFile(diskPath)
		draftStorageMu.Unlock()
		if err == nil {
			var loaded map[string]string
			if json.Unmarshal(b, &loaded) == nil && loaded != nil {
				if d, found := loaded[sid]; found {
					draft = d
					s.mu.Lock()
					if s.sessionDrafts == nil {
						s.sessionDrafts = make(map[string]string)
					}
					s.sessionDrafts[sid] = d
					s.mu.Unlock()
				}
			}
		}
	}
	return draft
}

// OpenSubagentDrillDown switches the chat pane in-place to inspect agentID's
// live thinking + tool timeline, lazily loading persisted transcripts if needed.
func (s *ChatStore) OpenSubagentDrillDown(agentID string) {
	if s == nil || s.ActiveSubagentID == nil {
		return
	}
	aid := strings.TrimSpace(agentID)
	if aid == "" {
		return
	}
	s.ActiveSubagentID.Set(aid)
	// Hydrate persisted transcript whenever this run's full trace has not been loaded yet.
	var needLoad bool
	found := false
	if s.Subagents != nil {
		for _, r := range s.Subagents.Peek() {
			if r.AgentID == aid {
				found = true
				if !r.TranscriptLoaded {
					needLoad = true
				}
				break
			}
		}
	}
	if !found {
		needLoad = true
	}
	if needLoad && s.Hooks.OnLoadSubagentTranscript != nil {
		loader := s.Hooks.OnLoadSubagentTranscript
		go func() {
			if evs, err := loader(aid); err == nil && len(evs) > 0 {
				s.MarshalUI(func() {
					s.HydrateSubagentTranscript(aid, evs)
				})
			}
		}()
	}
}

// ExitSubagentDrillDown returns to the main conversation without aborting any subagent.
func (s *ChatStore) ExitSubagentDrillDown() {
	if s != nil && s.ActiveSubagentID != nil {
		setStoreSignal(s, &s.ActiveSubagentID, "")
	}
}

// CancelSubagent requests cancellation of an active delegated subagent.
func (s *ChatStore) CancelSubagent(agentID string) bool {
	if s == nil || strings.TrimSpace(agentID) == "" {
		return false
	}
	ok := false
	if s.Hooks.OnCancelSubagent != nil {
		ok = s.Hooks.OnCancelSubagent(agentID)
	}
	if s.Subagents != nil {
		cur := append([]SubagentRun(nil), s.Subagents.Peek()...)
		changed := false
		for i := range cur {
			if cur[i].AgentID == agentID && !cur[i].Done {
				cur[i].Done = true
				cur[i].Cancelled = true
				cur[i].StepLabel = "已停止"
				cur[i].UpdatedAt = time.Now()
				changed = true
			}
		}
		if changed {
			s.Subagents.Set(cur)
			s.notifyAttention()
		}
	}
	return ok
}

// HydrateSubagents populates Subagents from persisted runtime.SubagentSummary records.
func (s *ChatStore) HydrateSubagents(summaries []runtime.SubagentSummary) {
	if s == nil || s.Subagents == nil {
		return
	}
	if len(summaries) == 0 {
		setStoreSignalFunc(s, &s.Subagents, nil)
		return
	}
	runs := make([]SubagentRun, 0, len(summaries))
	for _, sm := range summaries {
		step := "已完成"
		switch {
		case sm.Cancelled:
			step = "已停止"
		case sm.IsError:
			step = "执行失败"
		case !sm.Done:
			step = "后台分析中"
		}
		runs = append(runs, SubagentRun{
			AgentID:          sm.AgentID,
			ParentTurnID:     sm.ParentTurnID,
			TaskTitle:        sm.TaskTitle,
			StepLabel:        step,
			Text:             sm.Summary,
			ToolStepsUsed:    sm.ToolStepsUsed,
			InputTokens:      sm.InputTokens,
			OutputTokens:     sm.OutputTokens,
			ElapsedMs:        sm.ElapsedMs,
			StartedAt:        sm.StartedAt,
			UpdatedAt:        sm.UpdatedAt,
			Done:             sm.Done,
			Cancelled:        sm.Cancelled,
			IsError:          sm.IsError,
			Error:            sm.Error,
			TranscriptLoaded: false,
		})
	}
	setStoreSignalFunc(s, &s.Subagents, runs)
}

// HydrateSubagentTranscript replays persisted SubagentTraceEvent records into
// the matching SubagentRun for post-reload drill-down inspection.
func (s *ChatStore) HydrateSubagentTranscript(agentID string, events []runtime.SubagentTraceEvent) {
	if s == nil || s.Subagents == nil || len(events) == 0 {
		return
	}
	cur := append([]SubagentRun(nil), s.Subagents.Peek()...)
	idx := -1
	for i := range cur {
		if cur[i].AgentID == agentID {
			idx = i
			break
		}
	}
	var run SubagentRun
	if idx >= 0 {
		run = cur[idx]
	} else {
		run = SubagentRun{AgentID: agentID}
	}
	var thinkBuf, textBuf strings.Builder
	var tools []SubagentToolStep
	for _, ev := range events {
		if ev.TaskTitle != "" && run.TaskTitle == "" {
			run.TaskTitle = ev.TaskTitle
		}
		if ev.ParentTurnID != "" && run.ParentTurnID == "" {
			run.ParentTurnID = ev.ParentTurnID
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
		}
		switch ev.Kind {
		case "thinking":
			thinkBuf.WriteString(ev.Reasoning)
		case "text":
			textBuf.WriteString(ev.Text)
		case "tool_started":
			lbl := humanToolLabelZH(ev.ToolName, false)
			if strings.TrimSpace(ev.ToolName) == "" {
				lbl = formatSubagentStepZH(ev.StepLabel, "")
			}
			tools = append(tools, SubagentToolStep{
				ToolName: ev.ToolName,
				Label:    lbl,
				Status:   "running",
			})
		case "tool_result":
			st := "done"
			if ev.IsError {
				st = "error"
			}
			updated := false
			for j := len(tools) - 1; j >= 0; j-- {
				if tools[j].ToolName == ev.ToolName && tools[j].Status == "running" {
					tools[j].Status = st
					tools[j].Output = ev.ToolOutput
					updated = true
					break
				}
			}
			if !updated {
				lbl := humanToolLabelZH(ev.ToolName, false)
				if strings.TrimSpace(ev.ToolName) == "" {
					lbl = formatSubagentStepZH(ev.StepLabel, "")
				}
				tools = append(tools, SubagentToolStep{
					ToolName: ev.ToolName,
					Label:    lbl,
					Status:   st,
					Output:   ev.ToolOutput,
				})
			}
		case "completed":
			run.Done = true
			run.StepLabel = "已完成"
			if strings.TrimSpace(ev.Text) != "" && textBuf.Len() == 0 {
				textBuf.WriteString(ev.Text)
			}
		case "cancelled":
			run.Done = true
			run.Cancelled = true
			run.StepLabel = "已停止"
			run.Error = ev.Error
		case "error":
			run.Done = true
			run.IsError = true
			run.StepLabel = "执行失败"
			run.Error = ev.Error
		}
	}
	if thinkBuf.Len() > 0 {
		run.Thinking = thinkBuf.String()
	}
	if textBuf.Len() > 0 {
		run.Text = textBuf.String()
	}
	if len(tools) > 0 {
		run.Tools = tools
	}
	run.TranscriptLoaded = true
	if idx >= 0 {
		cur[idx] = run
	} else {
		cur = append(cur, run)
	}
	s.Subagents.Set(cur)
}

// ExportConversationMarkdown formats the active conversation in store as clean
// researcher-friendly Markdown (for /copy, /export, and the session menu).
func ExportConversationMarkdown(store *ChatStore) string {
	if store == nil {
		return ""
	}
	title := "AsterNous 对话记录"
	activeID := ""
	if store.ActiveSessionID != nil {
		activeID = store.ActiveSessionID.Peek()
	}
	if store.Sessions != nil && activeID != "" {
		for _, sm := range store.Sessions.Peek() {
			if sm.ID == activeID && strings.TrimSpace(sm.Title) != "" {
				title = sm.Title
				break
			}
		}
	}
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n\n")

	turns := store.Turns.Peek()
	for _, tm := range turns {
		if tm == nil {
			continue
		}
		text := strings.TrimSpace(tm.Text.Peek())
		thinking := strings.TrimSpace(tm.Thinking.Peek())
		if text == "" && thinking == "" {
			continue
		}
		if tm.Mine {
			b.WriteString("## 研究者\n\n")
			b.WriteString(runtime.FormatDisplayTextWithRefs(text))
			b.WriteString("\n\n")
		} else {
			b.WriteString("## AsterNous\n\n")
			if thinking != "" {
				b.WriteString("<details>\n<summary>思考过程</summary>\n\n")
				b.WriteString(thinking)
				b.WriteString("\n\n</details>\n\n")
			}
			if text != "" {
				b.WriteString(text)
				b.WriteString("\n\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
