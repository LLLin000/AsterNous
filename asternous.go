// Package asternous provides the public Pure-Go embedding facade for
// AsterLab's Scientific Design Harness.
package asternous

import (
	"context"

	einomodel "github.com/cloudwego/eino/components/model"

	"github.com/LLLin000/AsterNous/pkg/mcp"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type (
	Session        = runtime.Session
	SessionConfig  = runtime.SessionConfig
	TurnResult     = runtime.TurnResult
	ApprovalReq    = runtime.ApprovalRequest
	ModelConfig    = model.Config
	ModelDialect   = model.Dialect
	RetryConfig    = model.RetryConfig
	SourceConfig   = source.RouterConfig
	LiveDocument   = tx.LiveDocument
	HarnessGate    = tx.HarnessGate
	MCPServerCfg   = mcp.ServerConfig
	MCPRegistry    = mcp.Registry
	SkillsRegistry = skills.Registry
)

const (
	DialectOpenAI    = model.DialectOpenAI
	DialectAnthropic = model.DialectAnthropic
	DialectGemini    = model.DialectGemini
)

func OpenSession(ctx context.Context, cfg SessionConfig) (*Session, error) {
	return runtime.OpenSession(ctx, cfg)
}

func NewModel(cfg ModelConfig) (*model.Adapter, error) {
	return model.NewAdapter(cfg)
}

func NewRetryingModel(inner einomodel.ToolCallingChatModel, cfg RetryConfig) einomodel.ToolCallingChatModel {
	return model.NewRetryingModel(inner, cfg)
}

func NewFailoverModel(models ...einomodel.ToolCallingChatModel) einomodel.ToolCallingChatModel {
	return model.NewFailoverModel(models...)
}

func NewSourceRouter(cfg SourceConfig) *source.Router {
	return source.NewRouter(cfg)
}

func OpenLiveDocument(path string) (*LiveDocument, error) {
	return tx.OpenLiveDocument(path)
}

func NewHarnessGate(vaultRoot string, approveFn func(string) bool) *HarnessGate {
	return tx.NewHarnessGate(vaultRoot, approveFn)
}

func NewMCPRegistry() *MCPRegistry {
	return mcp.NewRegistry()
}

func NewSkillsRegistry(overrideDir string) (*SkillsRegistry, error) {
	return skills.NewRegistry(overrideDir)
}

func RunResearchSubContext(ctx context.Context, m einomodel.ToolCallingChatModel, router *source.Router, reg *skills.Registry, query string) (string, error) {
	return runtime.RunResearchSubContext(ctx, m, router, reg, query)
}
