// Package ui provides AsterNous's Pure-Go MyGo frontend module, implementing
// Tern-OMP native GUI grammar (Overlay Sheets, unified /login & /model pickers,
// 12 curated slash commands, floating composer island with 1px->2px real-window
// context meter, calm work folds, 500ms approval arming, dual steering/follow-up
// queue, session reload, compaction dividers, /skills, /mcp, and ultra-thin Settings)
// while reusing AsterUI primitives and preserving AsterLab's DraftWidget cards.
package ui

import (
	"context"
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
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/model"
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

// TurnExt stores AsterNous-specific reactive extensions keyed per TurnModel.ID
// without modifying AsterUI/agent.TurnModel.
type TurnExt struct {
	EntryID     string
	ToolMeta    map[string]ToolCallMeta // keyed by CallID / ToolCallID
	Subagents   *ui.Signal[[]SubagentStatus]
	Compactions *ui.Signal[[]CompactionDivider]
	Cancelled   *ui.Signal[bool]
	StartedAt   time.Time
	FinishedAt  time.Time
	ThinkingMs  *ui.Signal[int64]
	TxSummary   *ui.Signal[string]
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
	OnBranch         func(fromEntryID, label string) (string, error)
	OnRewind         func(toEntryID string) error
	OnCompact        func() error
	OnHandoff        func(localOnly bool) (string, string, error)
	OnQueueFollowUp  func(msg string)
	OnRemoveSteering func(idx int)
	OnRemoveFollowUp func(idx int)
	OnApproveSession func(interruptID string)
	OnDenyAndSteer   func(interruptID, feedback string)
	OnRetryLast      func(prompt string)
	OnRefreshList    func() ([]SessionMeta, error)
	OnSwitchSession  func(sessionID string) error
	OnNewSession     func()
}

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
	ApprovalMode     asternous.ApprovalMode
	AlwaysAskEdit    bool
	MaskSecrets      bool
}

// DefaultSettings returns safe scientific-harness defaults with
// ApprovalAutoEdit (workspace full permission inside VaultRoot).
func DefaultSettings() SettingsState {
	return SettingsState{
		Dialect:          asternous.DialectOpenAI,
		BaseURL:          "https://api.deepseek.com/v1",
		ModelID:          "deepseek-chat",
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
		ApprovalMode:     asternous.ApprovalAutoEdit,
		AlwaysAskEdit:    false,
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
// connection tests, or mobile top-right Save never lose unsaved user edits.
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
	ApprovalMode     *ui.Signal[string]
	AlwaysAskEdit    *ui.Signal[bool]
	MaskSecrets      *ui.Signal[bool]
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
	approvalArmedAt map[string]time.Time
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

	// Callbacks
	Hooks               SessionHooks
	OnInsertAsterML     func(string)
	OnTestConnection    func(SettingsState)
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
	s := &ChatStore{
		turns:           make(map[string]*agent.TurnModel),
		turnExt:         make(map[string]*TurnExt),
		sceneCards:      make(map[string]*vizui.SceneCardState),
		draftCards:      make(map[string]*DraftWidgetCardState),
		approvalArmedAt: make(map[string]time.Time),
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
		ModeLab:         ui.NewSignal(def.ModeLabShield),
		SettingsPage:    ui.NewSignal(SectionModels),
		MobileInDetail:  ui.NewSignal(false),
		Sessions:        ui.NewSignalFunc[[]SessionMeta](nil, nil),
		ActiveSessionID: ui.NewSignal("default"),
		ActiveBranch:    ui.NewSignal(""),
		Branches:        ui.NewSignalFunc[[]BranchOption](nil, nil),
		Ledger:          ui.NewSignalFunc[[]asternous.WorkspaceEntry](nil, nil),
		LedgerExpanded:  ui.NewSignal(false),
		Attachments:     ui.NewSignalFunc[[]PendingAttachment](nil, nil),
		AttachmentChips: ui.NewSignalFunc[[]agent.AttachmentChip](nil, nil),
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
		Cancelled:   ui.NewSignal(false),
		StartedAt:   time.Now(),
		ThinkingMs:  ui.NewSignal[int64](0),
		TxSummary:   ui.NewSignal(""),
	}
	s.turnExt[turnID] = ext
	return ext
}

// TurnExtOf returns reactive extensions for turnID (safe for rendering).
func (s *ChatStore) TurnExtOf(turnID string) *TurnExt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ensureTurnExtLocked(turnID)
}

// SetAuthStore injects an encrypted auth.Store and bumps AuthVersion.
func (s *ChatStore) SetAuthStore(st *auth.Store) {
	s.mu.Lock()
	s.authStore = st
	s.mu.Unlock()
	s.BumpAuthVersion()
}

// AuthStore returns the attached auth.Store (may be nil in pure headless mocks).
func (s *ChatStore) AuthStore() *auth.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authStore
}

func tryCurrentUIContext() (ctx *ui.Context) {
	defer func() {
		if recover() != nil {
			ctx = nil
		}
	}()
	return ui.Current()
}

// BumpAuthVersion triggers reactive refresh of auth badges, model lock state, and settings count.
func (s *ChatStore) BumpAuthVersion() {
	if s.AuthVersion == nil {
		return
	}
	if c := tryCurrentUIContext(); c != nil {
		c.Post(func() {
			s.AuthVersion.Set(s.AuthVersion.Peek() + 1)
		})
		return
	}
	s.AuthVersion.Set(s.AuthVersion.Peek() + 1)
}

// SetSkillsRegistry injects the skills registry used by /skills.
func (s *ChatStore) SetSkillsRegistry(reg *asternous.SkillsRegistry) {
	s.mu.Lock()
	s.skillsReg = reg
	s.mu.Unlock()
}

// SkillsRegistry returns the attached or lazily initialized builtin skills registry.
func (s *ChatStore) SkillsRegistry() *asternous.SkillsRegistry {
	s.mu.Lock()
	reg := s.skillsReg
	s.mu.Unlock()
	if reg != nil {
		return reg
	}
	r, err := asternous.NewSkillsRegistry("")
	if err != nil {
		return nil
	}
	s.mu.Lock()
	if s.skillsReg == nil {
		s.skillsReg = r
	}
	out := s.skillsReg
	s.mu.Unlock()
	return out
}

// SetMCPRegistry injects the MCP registry used by /mcp.
func (s *ChatStore) SetMCPRegistry(reg *asternous.MCPRegistry) {
	s.mu.Lock()
	s.mcpReg = reg
	s.mu.Unlock()
}

// MCPRegistry returns the attached or lazily created MCP registry.
func (s *ChatStore) MCPRegistry() *asternous.MCPRegistry {
	s.mu.Lock()
	if s.mcpReg == nil {
		s.mcpReg = asternous.NewMCPRegistry()
	}
	out := s.mcpReg
	s.mu.Unlock()
	return out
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

// ConfiguredProviderCount returns the number of non-local authenticated providers
// (including in-memory APIKey if set).
func (s *ChatStore) ConfiguredProviderCount() int {
	as := s.AuthStore()
	count := 0
	if as != nil {
		for _, spec := range auth.Catalog() {
			if spec.AuthKind == auth.AuthLocal || spec.AuthKind == auth.AuthCustom {
				continue
			}
			if c, ok := as.Resolve(context.Background(), spec.ID); ok && c.Origin != auth.OriginNone && c.Origin != auth.OriginLocal {
				count++
			}
		}
		if c, ok := as.Resolve(context.Background(), "custom"); ok && c.BaseURL != "" {
			count++
		}
		if count > 0 {
			return count
		}
	}
	if s.APIKey() != "" || isLocalModelEndpoint(s.Settings.Peek().BaseURL) {
		return 1
	}
	return 0
}

// IsProviderAuthenticated reports whether providerID has a usable credential
// (runtime/oauth/saved key/env/local keyless).
func (s *ChatStore) IsProviderAuthenticated(providerID string) bool {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	if pid == "ollama" || pid == "lmstudio" {
		return true
	}
	if as := s.AuthStore(); as != nil {
		if c, ok := as.Resolve(context.Background(), pid); ok {
			if c.Origin == auth.OriginLocal {
				return true
			}
			return c.Token() != "" || c.Kind == "custom" && c.BaseURL != ""
		}
	}
	if s.APIKey() != "" {
		st := s.Settings.Peek()
		if spec, ok := auth.LookupProvider(pid); ok && spec.Dialect == st.Dialect && (spec.DefaultBaseURL == "" || strings.EqualFold(strings.TrimRight(spec.DefaultBaseURL, "/"), strings.TrimRight(st.BaseURL, "/"))) {
			return true
		}
	}
	return false
}

// ProviderOriginOf returns the auth.Origin for providerID.
func (s *ChatStore) ProviderOriginOf(providerID string) auth.Origin {
	if as := s.AuthStore(); as != nil {
		if c, ok := as.Resolve(context.Background(), providerID); ok {
			return c.Origin
		}
	}
	return auth.OriginNone
}

// HasAuthenticatedModel reports whether the currently selected model's provider
// has usable credentials (or an explicit local endpoint / in-memory API key).
func (s *ChatStore) HasAuthenticatedModel() bool {
	st := s.Settings.Peek()
	if s.APIKey() != "" || isLocalModelEndpoint(st.BaseURL) {
		return true
	}
	reg := model.NewDefaultRegistry()
	if entry, ok := reg.GetModel(st.ModelID); ok {
		if entry.IsLocal {
			return true
		}
		if s.IsProviderAuthenticated(entry.ProviderID) {
			return true
		}
	}
	if as := s.AuthStore(); as != nil {
		if _, ok := as.ResolveFirstAvailable(context.Background(), ""); ok {
			// Check whether there is a non-local provider configured.
			for _, spec := range auth.Catalog() {
				if spec.AuthKind == auth.AuthLocal {
					continue
				}
				if c, ok := as.Resolve(context.Background(), spec.ID); ok && (c.Token() != "" || (c.Kind == "custom" && c.BaseURL != "")) {
					return true
				}
			}
		}
	}
	return false
}

// AdoptProviderDefaultModel implements omp's safe post-login model adoption rule:
// when a provider logs in, adopt its default model ONLY if force is true OR no
// model is currently authenticated/active.
func (s *ChatStore) AdoptProviderDefaultModel(providerID string, force bool) string {
	spec, ok := auth.LookupProvider(providerID)
	if !ok {
		return ""
	}
	if !force && s.HasActiveAuthenticatedSelection() {
		return s.SelectedModel.Peek()
	}
	nextModel := spec.DefaultModel
	if nextModel == "" && len(spec.Models) > 0 {
		nextModel = spec.Models[0].ID
	}
	st := s.Settings.Peek()
	if spec.Dialect != "" {
		st.Dialect = spec.Dialect
	}
	if spec.DefaultBaseURL != "" {
		st.BaseURL = spec.DefaultBaseURL
	}
	if nextModel != "" {
		st.ModelID = nextModel
	}
	s.mu.Lock()
	s.activeModelProv = spec.ID
	draft := s.settingsDraft
	s.mu.Unlock()
	s.Settings.Set(st)
	if nextModel != "" {
		s.SelectModel(nextModel)
	} else if draft != nil {
		draft.Dialect.Set(string(st.Dialect))
		draft.BaseURL.Set(st.BaseURL)
	}
	return nextModel
}

// HasActiveAuthenticatedSelection returns true when the current model specifically
// has a valid credential (used to decide whether post-login adopts the new provider).
func (s *ChatStore) HasActiveAuthenticatedSelection() bool {
	curModel := strings.TrimSpace(s.SelectedModel.Peek())
	if curModel == "" {
		return false
	}
	if s.APIKey() != "" {
		return true
	}
	reg := model.NewDefaultRegistry()
	if entry, ok := reg.GetModel(curModel); ok {
		if entry.IsLocal {
			return false // local fallback shouldn't block adopting a newly logged-in cloud provider
		}
		return s.IsProviderAuthenticated(entry.ProviderID)
	}
	return false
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

// EnsureSettingsDraft returns the persistent draft signals for RenderSettings,
// lazily initializing them from the current committed SettingsState.
func (s *ChatStore) EnsureSettingsDraft() *SettingsDraft {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settingsDraft != nil {
		return s.settingsDraft
	}
	st := s.Settings.Peek()
	appMode := string(st.ApprovalMode)
	if appMode == "" {
		appMode = string(asternous.ApprovalAutoEdit)
	}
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
		ApprovalMode:     ui.NewSignal(appMode),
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
	appMode := string(st.ApprovalMode)
	if appMode == "" {
		appMode = string(asternous.ApprovalAutoEdit)
	}
	d.ApprovalMode.Set(appMode)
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
	next.ApprovalMode = asternous.ApprovalMode(d.ApprovalMode.Peek())
	if next.ApprovalMode == "" {
		next.ApprovalMode = asternous.ApprovalAutoEdit
	}
	next.AlwaysAskEdit = next.ApprovalMode == asternous.ApprovalAskEveryTime
	next.MaskSecrets = true // security invariant: always enabled
	s.Settings.Set(next)
	s.ModeLab.Set(next.ModeLabShield)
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
	s.BumpAuthVersion()
}

// APIKey returns the stored model credential for in-process model wiring.
func (s *ChatStore) APIKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apiKey
}

// ExaKey returns the stored Exa credential for in-process router wiring.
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
	s.BumpAuthVersion()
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

// IsApprovalArmed reports whether interruptID has remained mounted for at least
// ApproveArmDuration (500ms), guarding against accidental key-in-flight confirms.
func (s *ChatStore) IsApprovalArmed(interruptID string, now time.Time) bool {
	s.mu.Lock()
	armedAt, ok := s.approvalArmedAt[interruptID]
	s.mu.Unlock()
	if !ok {
		return true
	}
	return now.Sub(armedAt) >= ApproveArmDuration
}

// SetApprovalArmedAt allows deterministic unit testing of the 500ms arming delay.
func (s *ChatStore) SetApprovalArmedAt(interruptID string, at time.Time) {
	s.mu.Lock()
	if s.approvalArmedAt == nil {
		s.approvalArmedAt = make(map[string]time.Time)
	}
	s.approvalArmedAt[interruptID] = at
	s.mu.Unlock()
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
	if s.approvalArmedAt == nil {
		s.approvalArmedAt = make(map[string]time.Time)
	}
	if _, exists := s.approvalArmedAt[req.InterruptID]; !exists {
		s.approvalArmedAt[req.InterruptID] = time.Now()
	}
	tm := s.ensureAssistantTurnLocked("restored-approval")
	tm.Done.Set(true)
	tm.Status.Set(agent.StatusWaiting)
	tm.Approval.Set(&agent.ApprovalSpec{
		InterruptID:  req.InterruptID,
		URI:          req.URI,
		ExpectedHash: req.ExpectedHash,
		DiffPreview:  req.DiffPreview,
		ModeLab:      s.ModeLab.Peek() || s.Settings.Peek().ModeLabShield,
	})
}

// ClearApproval removes the pending approval card on a turn after user decision.
func (s *ChatStore) ClearApproval(interruptID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.approvalArmedAt, interruptID)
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

// SelectModel updates SelectedModel, pushes it into RecentModels, and aligns
// Settings.Dialect/BaseURL/ModelID using the single-source pkg/model registry.
func (s *ChatStore) SelectModel(modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return
	}
	s.SelectedModel.Set(modelID)
	// Update recent list (MRU, cap 5).
	cur := s.RecentModels.Peek()
	nextRecent := []string{modelID}
	for _, id := range cur {
		if id != "" && id != modelID && len(nextRecent) < 5 {
			nextRecent = append(nextRecent, id)
		}
	}
	s.RecentModels.Set(nextRecent)

	st := ApplyModelPreset(s.Settings.Peek(), modelID)
	// Also apply probed local model URL if present.
	for _, pm := range s.ProbedModels.Peek() {
		if pm.ID == modelID && pm.BaseURL != "" {
			st.Dialect = pm.Dialect
			st.BaseURL = pm.BaseURL
			break
		}
	}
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
