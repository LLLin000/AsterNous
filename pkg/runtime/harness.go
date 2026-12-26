package runtime

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	modelpkg "github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type HarnessConfig struct {
	VaultRoot                string
	SessionID                string
	Model                    model.ToolCallingChatModel
	Host                     *host.Host
	Doc                      *tx.LiveDocument
	Gate                     *tx.HarnessGate
	Workspace                *WorkspaceLedger
	Router                   *source.Router
	Skills                   *skills.Registry
	MCP                      *mcp.Registry
	Instruction              string
	EnableStreaming          bool
	ACIMode                  ACIMode
	Advisor                  SemanticAdvisor
	ActiveSelection          string
	ApprovalMode             ApprovalMode
	AlwaysAskEdit            bool
	AutoApproveEdit          bool
	ModelProfile             *modelpkg.ModelProfile
	MaxToolSteps             int
	MaxIterations            int
	MaxSessionTokens         int
	MaxMessagesBeforeCompact int
	EvalPolicy               EvalPolicy
	AskUserHandler           AskUserHandler
	Schemes                  *SchemeRegistry
	// SummarizerModel optionally enables Tier-1 LLM scientific handoff compaction
	// via BuildScientificHandoffPrompt with automatic VerifyIdentifierFidelity
	// verification and fallback to DefaultScientificSummarizer.
	SummarizerModel model.ToolCallingChatModel
}

// ScientificHarness owns the pure-Go unified agent loop, 4+1 minimal tool surface,
// SchemeRegistry, single telemetry/guard pipeline, EventBus, SessionTree, Compactor, and ACI service.
type ScientificHarness struct {
	Config      HarnessConfig
	Instruction string
	Tools       []LoopTool
	Schemes     *SchemeRegistry
	Agents      *AgentStore
	Store       *tx.DiskCheckPointStore
	Viz         *VizTool
	Skills      *skills.Registry
	MCP         *mcp.Registry
	Bus         *control.EventBus
	Steering    *control.SteeringQueue
	FollowUp    *control.FollowUpQueue
	Doom        *control.DoomLoopGuard
	Budget      *control.BudgetGuard
	Tree        *tx.SessionTree
	Trace       *tx.TraceLogger
	Comp        *compaction.Compactor
	ACI         *aci.Service
	Drafts      *aci.DraftStore
	ACIHooks    *aci.TelemetryHooks

	ApprovalMode  ApprovalMode
	grantsMu      sync.Mutex
	SessionGrants map[string]bool

	effectiveHost *host.Host
	maxIterations int
	telemetry     *toolTelemetry
	subagents     *subagentCancelRegistry
}

// CancelSubagent cancels an in-flight delegated subagent by agentID.
// Returns true if the subagent was active and cancelled.
func (h *ScientificHarness) CancelSubagent(agentID string) bool {
	if h == nil || h.subagents == nil {
		return false
	}
	return h.subagents.Cancel(agentID)
}

func (h *ScientificHarness) registerSubagentCancel(agentID string, cancel context.CancelFunc) func() {
	if h == nil || h.subagents == nil {
		return func() {}
	}
	return h.subagents.Register(agentID, cancel)
}

// GrantSession caches a session-scoped write approval grant for ApprovalSessionSmart.
func (h *ScientificHarness) GrantSession(key string) {
	if h == nil || key == "" {
		return
	}
	h.grantsMu.Lock()
	if h.SessionGrants == nil {
		h.SessionGrants = make(map[string]bool)
	}
	h.SessionGrants[key] = true
	h.grantsMu.Unlock()
}

// HasSessionGrant checks whether key has been granted for this session.
func (h *ScientificHarness) HasSessionGrant(key string) bool {
	if h == nil || key == "" {
		return false
	}
	h.grantsMu.Lock()
	ok := h.SessionGrants[key]
	h.grantsMu.Unlock()
	return ok
}

// ClearSessionGrants removes all cached session-scoped approval grants.
func (h *ScientificHarness) ClearSessionGrants() {
	if h == nil {
		return
	}
	h.grantsMu.Lock()
	h.SessionGrants = make(map[string]bool)
	h.grantsMu.Unlock()
}

// SetActiveTurn updates the active SessionID and TurnID for event attribution.
func (h *ScientificHarness) SetActiveTurn(sessionID, turnID string) {
	if h != nil && h.telemetry != nil {
		h.telemetry.SetActiveTurn(sessionID, turnID)
	}
}

func (h *ScientificHarness) docHash() string {
	if h == nil {
		return ""
	}
	if h.effectiveHost != nil && h.effectiveHost.Docs != nil {
		return h.effectiveHost.Docs.DiskHash()
	}
	if h.Config.Doc != nil {
		return h.Config.Doc.DiskHash
	}
	return ""
}

func (h *ScientificHarness) loopConfig(turnID string) LoopConfig {
	sid := h.Config.SessionID
	if sid == "" {
		sid = "default"
	}
	var diagFn func() []aci.DiagnosticItem
	if h.ACI != nil {
		diagFn = h.ACI.DiagnoseCurrent
	}
	return LoopConfig{
		SessionID:        sid,
		TurnID:           turnID,
		Model:            h.Config.Model,
		ModelProfile:     h.Config.ModelProfile,
		Instruction:      h.Instruction,
		Tools:            h.Tools,
		EnableStreaming:  h.Config.EnableStreaming,
		MaxIterations:    h.maxIterations,
		VaultRoot:        h.Config.VaultRoot,
		ApprovalMode:     h.ApprovalMode,
		AlwaysAskEdit:    h.Config.AlwaysAskEdit,
		AutoApproveEdit:  h.Config.AutoApproveEdit,
		HasSessionGrant:  h.HasSessionGrant,
		Bus:              h.Bus,
		Steering:         h.Steering,
		Doom:             h.Doom,
		Watchdog:         &control.WatchdogConfig{StreamSilence: 90 * time.Second, ChattySilence: 45 * time.Second, ToolSilence: 180 * time.Second},
		Budget:           h.Budget,
		Trace:            h.Trace,
		Tree:             h.Tree,
		DiagnosePostEdit: diagFn,
		DocHashFn:        h.docHash,
	}
}

// RunTurn executes a single turn on the pure-Go unified agent loop.
func (h *ScientificHarness) RunTurn(ctx context.Context, turnID string, msgs []*schema.Message, turnStart time.Time) (*LoopOutcome, error) {
	return runLoop(ctx, h.loopConfig(turnID), msgs, nil, nil, turnStart)
}

// LoopHooks provides optional per-turn callbacks wired by Session into runLoop.
type LoopHooks struct {
	MidTurnCompact        func(ctx context.Context, msgs []*schema.Message, lastPromptTokens int) ([]*schema.Message, *compaction.CompactionResult, error)
	ForceCompact          func(ctx context.Context, msgs []*schema.Message, reason string) ([]*schema.Message, *compaction.CompactionResult, error)
	AboveCompactThreshold func(msgs []*schema.Message, lastPromptTokens int) bool
	PrefixGuard           *PrefixEpochGuard
}

// RunTurnWithMidCompact executes a turn with an optional mid-turn compaction hook.
func (h *ScientificHarness) RunTurnWithMidCompact(
	ctx context.Context,
	turnID string,
	msgs []*schema.Message,
	turnStart time.Time,
	midCompact func(ctx context.Context, msgs []*schema.Message, lastPromptTokens int) ([]*schema.Message, *compaction.CompactionResult, error),
) (*LoopOutcome, error) {
	return h.RunTurnWithHooks(ctx, turnID, msgs, turnStart, LoopHooks{MidTurnCompact: midCompact})
}

// RunTurnWithHooks executes a turn with full session lifecycle hooks (mid-turn
// compaction, forced overflow/length recovery compaction, threshold check, and
// PrefixEpochGuard cache telemetry).
func (h *ScientificHarness) RunTurnWithHooks(
	ctx context.Context,
	turnID string,
	msgs []*schema.Message,
	turnStart time.Time,
	hooks LoopHooks,
) (*LoopOutcome, error) {
	lcfg := h.loopConfig(turnID)
	lcfg.MidTurnCompact = hooks.MidTurnCompact
	lcfg.ForceCompact = hooks.ForceCompact
	lcfg.AboveCompactThreshold = hooks.AboveCompactThreshold
	lcfg.PrefixGuard = hooks.PrefixGuard
	return runLoop(ctx, lcfg, msgs, nil, nil, turnStart)
}

// ResumeTurn resumes a suspended pure-JSON LoopCheckpoint after an approval decision.
func (h *ScientificHarness) ResumeTurn(ctx context.Context, turnID string, cp *LoopCheckpoint, approved bool, turnStart time.Time) (*LoopOutcome, error) {
	return runLoop(ctx, h.loopConfig(turnID), nil, cp, &approved, turnStart)
}

func NewScientificHarness(ctx context.Context, cfg HarnessConfig) (*ScientificHarness, error) {
	_ = ctx
	if cfg.Router == nil && strings.TrimSpace(cfg.VaultRoot) != "" {
		cfg.Router = source.NewRouter(source.RouterConfig{VaultRoot: cfg.VaultRoot})
	}
	reg := cfg.Skills
	if reg == nil {
		var err error
		reg, err = skills.NewRegistry(filepath.Join(cfg.VaultRoot, ".asterlab", "skills"))
		if err != nil {
			return nil, err
		}
	}
	skillIdx, err := reg.ReadURI("skill://index")
	if err != nil {
		return nil, err
	}
	instr := cfg.Instruction
	if instr == "" {
		vaultInstr := LoadVaultInstructions(cfg.VaultRoot)
		instr = BuildStaticPrefixWithInstructions(skillIdx, vaultInstr)
	}

	approvalMode := ResolveApprovalMode(cfg.ApprovalMode, cfg.AlwaysAskEdit, cfg.AutoApproveEdit)
	cfg.ApprovalMode = approvalMode
	cfg.AutoApproveEdit = approvalMode == ApprovalAutoEdit
	cfg.AlwaysAskEdit = approvalMode == ApprovalAskEveryTime

	bus := control.NewEventBus()
	doom := control.NewDoomLoopGuard(3)
	budgetCfg, maxIterations, compactMsgs := resolveModelProfileBudgets(cfg)
	budget := control.NewBudgetGuard(budgetCfg)
	sid := cfg.SessionID
	if sid == "" {
		sid = "default"
	}
	tree, err := tx.OpenSessionTree(cfg.VaultRoot, sid)
	if err != nil {
		return nil, err
	}
	trace := tx.NewTraceLogger(cfg.VaultRoot, sid)

	mcpReg := cfg.MCP
	if mcpReg == nil {
		mcpReg = mcp.NewRegistry()
	}

	effectiveHost := cfg.Host
	if effectiveHost == nil {
		effectiveHost = astercorehost.NewHost(cfg.Doc, cfg.Gate)
	}

	tt := &toolTelemetry{Bus: bus, Doom: doom, Budget: budget, Trace: trace}
	viz := &VizTool{Viz: effectiveHost.Viz}

	draftStore, err := aci.OpenDraftStore(cfg.VaultRoot, sid)
	if err != nil {
		return nil, err
	}
	advisor := cfg.Advisor
	switch cfg.ACIMode {
	case ACIKeyword:
		if advisor == nil {
			advisor = aci.KeywordAdvisor{}
		}
	case ACINLRouter:
		// Reserve KeywordAdvisor strictly for ACIKeyword; if ONNX advisor is
		// nil or unavailable, degrade cleanly to no advisor.
		if advisor != nil && !advisor.Available() {
			advisor = nil
		}
	}
	aciHooks := &aci.TelemetryHooks{
		Bus:        bus,
		Doom:       doom,
		Budget:     budget,
		Trace:      trace,
		ActiveTurn: tt.activeTurn,
	}
	aciSvc := aci.NewService(aci.Config{
		Host:            effectiveHost,
		Doc:             cfg.Doc,
		Gate:            cfg.Gate,
		Drafts:          draftStore,
		Advisor:         advisor,
		ActiveSelection: cfg.ActiveSelection,
		SessionID:       sid,
		AlwaysAskEdit:   cfg.AlwaysAskEdit,
		AutoApproveEdit: cfg.AutoApproveEdit,
		OnDraftUpdated:  aciHooks.PublishDraftWidget,
	})

	schemes := cfg.Schemes
	if schemes == nil {
		schemes = NewDefaultSchemeRegistry()
	}

	store := tx.NewDiskCheckPointStore(cfg.VaultRoot)
	h := &ScientificHarness{
		Config:        cfg,
		Instruction:   instr,
		Schemes:       schemes,
		Agents:        NewAgentStore(),
		Store:         store,
		Viz:           viz,
		Skills:        reg,
		MCP:           mcpReg,
		Bus:           bus,
		Steering:      control.NewSteeringQueue(),
		FollowUp:      control.NewFollowUpQueue(),
		Doom:          doom,
		Budget:        budget,
		Tree:          tree,
		Trace:         trace,
		Comp: compaction.NewCompactor(compaction.Config{
			MaxMessages:  compactMsgs,
			KeepRecent:   4,
			Summarizer:   compaction.DefaultScientificSummarizer,
			HandoffModel: cfg.SummarizerModel,
		}),
		ACI:           aciSvc,
		Drafts:        draftStore,
		ACIHooks:      aciHooks,
		ApprovalMode:  approvalMode,
		SessionGrants: make(map[string]bool),
		effectiveHost: effectiveHost,
		maxIterations: maxIterations,
		telemetry:     tt,
		subagents:     newSubagentCancelRegistry(),
	}
	h.Tools = buildUnifiedTools(h, cfg, effectiveHost, reg, mcpReg)
	return h, nil
}

// CompactHistory compacts conversation messages while anchoring L1 invariants
// and persisted confirmed_decision Q&A pairs from SessionTree & WorkspaceLedger
// so units, sample counts, constraints, and user-confirmed decisions are never dropped.
func (h *ScientificHarness) CompactHistory(ctx context.Context, messages []*schema.Message, wl *WorkspaceLedger, extra []compaction.Invariant) (*compaction.CompactionResult, error) {
	pinned := h.collectPinnedInvariants(wl, extra)
	decisions := h.collectConfirmedDecisions(wl)
	if len(decisions) == 0 {
		return h.Comp.Compact(ctx, messages, pinned)
	}
	comp := compaction.NewCompactor(compaction.Config{
		MaxMessages:        h.Config.MaxMessagesBeforeCompact,
		KeepRecent:         4,
		Summarizer:         compaction.DefaultScientificSummarizer,
		HandoffModel:       h.Config.SummarizerModel,
		ConfirmedDecisions: decisions,
	})
	return comp.Compact(ctx, messages, pinned)
}

// CompactHistoryForce triggers compaction whenever len(messages) > KeepRecent
// (used when outbound token threshold fires before MaxMessages is reached).
func (h *ScientificHarness) CompactHistoryForce(ctx context.Context, messages []*schema.Message, wl *WorkspaceLedger, extra []compaction.Invariant) (*compaction.CompactionResult, error) {
	pinned := h.collectPinnedInvariants(wl, extra)
	decisions := h.collectConfirmedDecisions(wl)
	if len(decisions) == 0 {
		return h.Comp.CompactForce(ctx, messages, pinned)
	}
	comp := compaction.NewCompactor(compaction.Config{
		MaxMessages:        h.Config.MaxMessagesBeforeCompact,
		KeepRecent:         4,
		Summarizer:         compaction.DefaultScientificSummarizer,
		HandoffModel:       h.Config.SummarizerModel,
		ConfirmedDecisions: decisions,
	})
	return comp.CompactForce(ctx, messages, pinned)
}

func (h *ScientificHarness) collectConfirmedDecisions(wl *WorkspaceLedger) []compaction.ConfirmedDecision {
	var out []compaction.ConfirmedDecision
	if h != nil && h.Tree != nil {
		if lin, err := h.Tree.Lineage(h.Tree.ActiveLeaf()); err == nil {
			for _, e := range lin {
				if e.Kind == "confirmed_decision" {
					out = append(out, compaction.ConfirmedDecision{
						Question:  e.Question,
						Answer:    e.Answer,
						Timestamp: e.Timestamp,
					})
				}
			}
		}
	}
	if wl != nil {
		for _, e := range wl.Entries {
			if e.Kind == StateConfirmedDecision && !e.Resolved && e.Summary != "" {
				q, a := splitConfirmedSummary(e.Summary)
				out = append(out, compaction.ConfirmedDecision{
					Question:  q,
					Answer:    a,
					Timestamp: e.UpdatedAt,
				})
			}
		}
	}
	return out
}

func splitConfirmedSummary(s string) (string, string) {
	for _, sep := range []string{" -> ", " → ", " => "} {
		if idx := strings.Index(s, sep); idx >= 0 {
			return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+len(sep):])
		}
	}
	return "", strings.TrimSpace(s)
}

func (h *ScientificHarness) collectPinnedInvariants(wl *WorkspaceLedger, extra []compaction.Invariant) []compaction.Invariant {
	pinned := append([]compaction.Invariant(nil), extra...)
	if wl != nil {
		for _, e := range wl.Entries {
			switch e.Kind {
			case StateUserConstraint:
				pinned = append(pinned, compaction.Invariant{Kind: "user_constraint", Value: e.Summary, Source: "workspace"})
			case StateConfirmedDecision:
				pinned = append(pinned, compaction.Invariant{Kind: "confirmed_decision", Value: e.Summary, Source: "workspace"})
			case StateOpenQuestion:
				pinned = append(pinned, compaction.Invariant{Kind: "open_question", Value: e.Summary, Source: "workspace"})
			case StateRejectedOption:
				pinned = append(pinned, compaction.Invariant{Kind: "rejected_option", Value: e.Summary, Source: "workspace"})
			}
		}
	}
	return pinned
}

// RunResearchSubContext is a backwards-compatible wrapper that executes a
// read-only delegated subagent reusing the exact same pure-Go runLoop engine.
func RunResearchSubContext(ctx context.Context, m model.ToolCallingChatModel, router *source.Router, reg *skills.Registry, query string) (string, error) {
	res, err := RunDelegateSubagent(ctx, DelegateConfig{
		Model:        m,
		Router:       router,
		Skills:       reg,
		MaxToolSteps: 8,
		Query:        query,
	})
	if err != nil {
		return "", err
	}
	return res.Summary, nil
}

// resolveModelProfileBudgets is the SINGLE canonical resolver for budget,
// max iterations, and compaction threshold across Session and ScientificHarness.
func resolveModelProfileBudgets(cfg HarnessConfig) (budgetCfg control.BudgetConfig, maxIterations int, compactMsgs int) {
	maxToolSteps := cfg.MaxToolSteps
	maxSessionTokens := cfg.MaxSessionTokens
	warnRatio := 0.8
	compactMsgs = cfg.MaxMessagesBeforeCompact

	if p := cfg.ModelProfile; p != nil {
		if maxToolSteps <= 0 {
			switch {
			case p.ContextWindow >= 200000:
				maxToolSteps = 32
			case p.ThinkingEffort == "low":
				maxToolSteps = 16
			default:
				maxToolSteps = 24
			}
		}
		// Keep MaxSessionTokens == 0 (unlimited cumulative multi-turn billing) unless
		// explicitly configured > 0; active per-turn context occupancy is governed by
		// compaction, whereas capping cumulative billing at 1x ContextWindow would
		// permanently lock out tools after ~5-7 turns in long multi-day sessions.
		if p.CompactThresholdRatio > 0 && p.CompactThresholdRatio <= 1 {
			warnRatio = p.CompactThresholdRatio
		}
		if compactMsgs <= 0 {
			switch {
			case p.ContextWindow >= 500000:
				compactMsgs = 200
			case p.ContextWindow >= 180000:
				compactMsgs = 120
			default:
				compactMsgs = 60
			}
		}
	}
	if maxToolSteps <= 0 {
		maxToolSteps = 24
	}
	if compactMsgs <= 0 {
		compactMsgs = 60
	}
	maxIterations = cfg.MaxIterations
	if maxIterations <= 0 {
		if cfg.ModelProfile != nil {
			maxIterations = maxToolSteps + 4
		} else {
			maxIterations = 20
		}
	}
	budgetCfg = control.BudgetConfig{
		MaxToolSteps:     maxToolSteps,
		MaxSessionTokens: maxSessionTokens,
		WarnRatio:        warnRatio,
	}
	return budgetCfg, maxIterations, compactMsgs
}
