package runtime

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type HarnessConfig struct {
	VaultRoot       string
	SessionID       string
	Model           model.ToolCallingChatModel
	Host            *host.Host
	Doc             *tx.LiveDocument
	Gate            *tx.HarnessGate
	Workspace       *WorkspaceLedger
	Router          *source.Router
	Skills          *skills.Registry
	MCP             *mcp.Registry
	Instruction     string
	EnableStreaming bool
	ACIMode         ACIMode
	Advisor         SemanticAdvisor
	ActiveSelection string
}

type ScientificHarness struct {
	Agent     *adk.ChatModelAgent
	Runner    *adk.Runner
	Store     *tx.DiskCheckPointStore
	Viz       *VizTool
	Skills    *skills.Registry
	MCP       *mcp.Registry
	Bus       *control.EventBus
	Steering  *control.SteeringQueue
	Doom      *control.DoomLoopGuard
	Budget    *control.BudgetGuard
	Tree      *tx.SessionTree
	Trace     *tx.TraceLogger
	Comp      *compaction.Compactor
	ACI       *aci.Service
	Drafts    *aci.DraftStore
	ACIHooks  *aci.TelemetryHooks
	telemetry *toolTelemetry
}

// SetActiveTurn updates the active SessionID and TurnID for tool event attribution.
func (h *ScientificHarness) SetActiveTurn(sessionID, turnID string) {
	if h != nil && h.telemetry != nil {
		h.telemetry.SetActiveTurn(sessionID, turnID)
	}
}

func NewScientificHarness(ctx context.Context, cfg HarnessConfig) (*ScientificHarness, error) {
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
		if cfg.ACIMode != ACILegacy {
			instr = BuildStaticPrefixWithACI(skillIdx)
		} else {
			instr = BuildStaticPrefix(skillIdx)
		}
	}

	bus := control.NewEventBus()
	doom := control.NewDoomLoopGuard(3)
	budget := control.NewBudgetGuard(control.BudgetConfig{})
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
	viz := &VizTool{Viz: effectiveHost.Viz, Telemetry: tt}
	tools := []tool.BaseTool{
		&ReadTool{Router: cfg.Router, Doc: cfg.Doc, Docs: effectiveHost.Docs, Workspace: effectiveHost.Workspace, WorkspaceLedger: cfg.Workspace, Skills: reg, MCP: mcpReg, SpillMaxByte: 16384, Telemetry: tt},
		&CalcTool{Compute: effectiveHost.Compute, Telemetry: tt},
		viz,
		&EditTool{Doc: cfg.Doc, Docs: effectiveHost.Docs, Gate: cfg.Gate, WorkspaceLedger: cfg.Workspace, Telemetry: tt},
	}

	var aciSvc *aci.Service
	var draftStore *aci.DraftStore
	var aciHooks *aci.TelemetryHooks
	if cfg.ACIMode != ACILegacy {
		draftStore, err = aci.OpenDraftStore(cfg.VaultRoot, sid)
		if err != nil {
			return nil, err
		}
		advisor := cfg.Advisor
		if advisor == nil && (cfg.ACIMode == ACIKeyword || cfg.ACIMode == ACINLRouter) {
			advisor = aci.KeywordAdvisor{}
		}
		aciHooks = &aci.TelemetryHooks{
			Bus:        bus,
			Doom:       doom,
			Budget:     budget,
			Trace:      trace,
			ActiveTurn: tt.activeTurn,
		}
		aciSvc = aci.NewService(aci.Config{
			Host:            effectiveHost,
			Doc:             cfg.Doc,
			Gate:            cfg.Gate,
			Drafts:          draftStore,
			Advisor:         advisor,
			ActiveSelection: cfg.ActiveSelection,
			SessionID:       sid,
			OnDraftUpdated:  aciHooks.PublishDraftWidget,
		})
		tools = append(tools, aci.BuildTools(aciSvc, aciHooks)...)
	}

	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        "asternous",
		Description: "AsterLab Scientific Design Harness",
		Instruction: instr,
		Model:       cfg.Model,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: tools,
				ToolCallMiddlewares: []compose.ToolMiddleware{
					{
						Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
							return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
								out, err := next(ctx, input)
								if err != nil {
									if _, ok := compose.ExtractInterruptInfo(err); ok {
										return out, err
									}
									if _, ok := compose.IsInterruptRerunError(err); ok {
										return out, err
									}
									return &compose.ToolOutput{
										Result: fmt.Sprintf("[TOOL_ERROR] %s", err.Error()),
									}, nil
								}
								return out, nil
							}
						},
					},
				},
			},
		},
	})
	if err != nil {
		return nil, err
	}

	store := tx.NewDiskCheckPointStore(cfg.VaultRoot)
	runner := adk.NewRunner(ctx, adk.RunnerConfig{
		Agent:           agent,
		CheckPointStore: store,
		EnableStreaming: cfg.EnableStreaming,
	})
	return &ScientificHarness{
		Agent:    agent,
		Runner:   runner,
		Store:    store,
		Viz:      viz,
		Skills:   reg,
		MCP:      mcpReg,
		Bus:      bus,
		Steering: control.NewSteeringQueue(),
		Doom:     doom,
		Budget:   budget,
		Tree:     tree,
		Trace:     trace,
		Comp:      compaction.NewCompactor(compaction.Config{}),
		ACI:       aciSvc,
		Drafts:    draftStore,
		ACIHooks:  aciHooks,
		telemetry: tt,
	}, nil
}

// CompactHistory compacts conversation messages while anchoring L1 invariants
// from WorkspaceLedger so units, sample counts, constraints, and rejected
// options are never dropped.
func (h *ScientificHarness) CompactHistory(ctx context.Context, messages []*schema.Message, wl *WorkspaceLedger, extra []compaction.Invariant) (*compaction.CompactionResult, error) {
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
	return h.Comp.Compact(ctx, messages, pinned)
}

// RunResearchSubContext executes an isolated read-only sub-context (read + calc
// only, zero edit permission) to digest multi-source evidence without polluting
// the main conversation window.
func RunResearchSubContext(ctx context.Context, m model.ToolCallingChatModel, router *source.Router, reg *skills.Registry, query string) (string, error) {
	tools := []tool.BaseTool{
		&ReadTool{Router: router, Skills: reg},
		&CalcTool{},
	}
	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        "asternous-research-subcontext",
		Description: "Read-only evidence synthesis sub-context",
		Instruction: "Read-only research sub-context. Use read and calc to verify evidence with verbatim quotes. Never fabricate citations.",
		Model:       m,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: tools,
				ToolCallMiddlewares: []compose.ToolMiddleware{
					{
						Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
							return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
								out, err := next(ctx, input)
								if err != nil {
									if _, ok := compose.ExtractInterruptInfo(err); ok {
										return out, err
									}
									if _, ok := compose.IsInterruptRerunError(err); ok {
										return out, err
									}
									return &compose.ToolOutput{
										Result: fmt.Sprintf("[TOOL_ERROR] %s", err.Error()),
									}, nil
								}
								return out, nil
							}
						},
					},
				},
			},
		},
	})
	if err != nil {
		return "", err
	}
	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent})
	iter := runner.Query(ctx, query)
	var last string
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			return "", ev.Err
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil && ev.Output.MessageOutput.Message != nil {
			last = ev.Output.MessageOutput.Message.Content
		}
	}
	if last == "" {
		return "", fmt.Errorf("research sub-context produced empty output")
	}
	return last, nil
}

func ExtractToolInterruptID(ev *adk.AgentEvent) string {
	if ev == nil || ev.Action == nil || ev.Action.Interrupted == nil || len(ev.Action.Interrupted.InterruptContexts) == 0 {
		return ""
	}
	c := ev.Action.Interrupted.InterruptContexts[0]
	for c != nil {
		if len(c.Address) > 0 && c.Address[len(c.Address)-1].Type == adk.AddressSegmentTool {
			return c.ID
		}
		c = c.Parent
	}
	return ""
}
