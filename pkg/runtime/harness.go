package runtime

import (
	"context"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"

	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type HarnessConfig struct {
	VaultRoot   string
	Model       model.ToolCallingChatModel
	Doc         *tx.LiveDocument
	Gate        *tx.HarnessGate
	Router      *source.Router
	Instruction string
}

type ScientificHarness struct {
	Agent  *adk.ChatModelAgent
	Runner *adk.Runner
	Store  *tx.DiskCheckPointStore
	Viz    *VizTool
}

func NewScientificHarness(ctx context.Context, cfg HarnessConfig) (*ScientificHarness, error) {
	if cfg.Instruction == "" {
		cfg.Instruction = "You are AsterNous, a Scientific Design Harness. Use read, calc, viz, and edit."
	}
	viz := NewVizTool()
	tools := []tool.BaseTool{
		&ReadTool{Router: cfg.Router},
		&CalcTool{},
		viz,
		&EditTool{Doc: cfg.Doc, Gate: cfg.Gate},
	}

	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        "asternous",
		Description: "AsterLab Scientific Design Harness",
		Instruction: cfg.Instruction,
		Model:       cfg.Model,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: tools,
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
	})
	return &ScientificHarness{
		Agent:  agent,
		Runner: runner,
		Store:  store,
		Viz:    viz,
	}, nil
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
