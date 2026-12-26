// Package asternous provides the public Pure-Go embedding facade for
// AsterLab's Scientific Design Harness.
package asternous

import (
	"context"

	einomodel "github.com/cloudwego/eino/components/model"

	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/host/standalone"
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
	SessionSummary = runtime.SessionSummary
	ApprovalMode   = runtime.ApprovalMode
	EvalPolicy     = runtime.EvalPolicy
	EvalArtifact   = runtime.EvalArtifact
	EvalResult     = runtime.EvalResult
	TurnResult     = runtime.TurnResult
	ApprovalReq    = runtime.ApprovalRequest
	Attachment     = runtime.Attachment
	AuthStore      = auth.Store
	AuthCredential = auth.Credential
	AuthOrigin     = auth.Origin
	AuthStatus     = auth.Status
	AuthKind       = auth.AuthKind
	ProviderSpec   = auth.ProviderSpec
	ProviderGroup  = auth.ProviderGroup
	OAuthToken     = auth.OAuthToken
	PKCEFlow       = auth.PKCEFlow
	PKCECallbacks  = auth.PKCECallbacks
	DeviceCodeInfo = auth.DeviceCodeInfo
	DeviceCodeCB   = auth.DeviceCodeCallbacks
	ConfiguredProv = auth.ConfiguredProvider
	Host           = host.Host
	DocumentHost   = host.DocumentHost
	ComputeHost    = host.ComputeHost
	VizHost        = host.VizHost
	QuantityInput  = host.QuantityInput
	ComputeResult  = host.ComputeResult
	ModelConfig        = model.Config
	ModelDialect       = model.Dialect
	ModelProfile       = model.ModelProfile
	RetryConfig        = model.RetryConfig
	SourceConfig   = source.RouterConfig
	SearchProvider = source.SearchProvider
	SearchHit      = source.SearchHit
	ExaProvider    = source.ExaProvider
	LiveDocument   = tx.LiveDocument
	HarnessGate    = tx.HarnessGate
	MCPServerCfg   = mcp.ServerConfig
	MCPRegistry    = mcp.Registry
	SkillsRegistry  = skills.Registry
	WorkspaceEntry  = runtime.WorkspaceEntry
	InfoStateKind   = runtime.InfoStateKind
	ACIMode          = runtime.ACIMode
	SemanticAdvisor  = runtime.SemanticAdvisor
	ToolRankItem     = runtime.ToolRankItem
	ObjectLocateHint = runtime.ObjectLocateHint
	DraftWidget        = runtime.DraftWidget
	OperationTargetRef = runtime.OperationTargetRef
	ACIResponse        = runtime.ACIResponse
	ActivePageContext  = runtime.ActivePageContext
	SubagentTraceEvent = runtime.SubagentTraceEvent
	SubagentSummary    = runtime.SubagentSummary
	InlineReference    = runtime.InlineReference
	ResolvedReference  = runtime.ResolvedReference
	BranchLeaf         = tx.BranchLeaf
	TurnUsageRecord    = tx.TurnUsageRecord
)

const (
	DialectOpenAI          = model.DialectOpenAI
	DialectOpenAIResponses = model.DialectOpenAIResponses
	DialectAnthropic       = model.DialectAnthropic
	DialectGemini          = model.DialectGemini

	ApprovalAutoEdit     = runtime.ApprovalAutoEdit
	ApprovalSessionSmart = runtime.ApprovalSessionSmart
	ApprovalAskEveryTime = runtime.ApprovalAskEveryTime

	StateConfirmedFact     = runtime.StateConfirmedFact
	StateUserConstraint    = runtime.StateUserConstraint
	StateCandidateOption   = runtime.StateCandidateOption
	StateEvidenceRef       = runtime.StateEvidenceRef
	StateAISuggestion      = runtime.StateAISuggestion
	StateConfirmedDecision = runtime.StateConfirmedDecision
	StateOpenQuestion      = runtime.StateOpenQuestion
	StateRejectedOption    = runtime.StateRejectedOption

	ACIUnified  = runtime.ACIUnified
	ACILegacy   = runtime.ACILegacy
	ACIAll      = runtime.ACIAll
	ACIKeyword  = runtime.ACIKeyword
	ACINLRouter = runtime.ACINLRouter
)

func OpenSession(ctx context.Context, cfg SessionConfig) (*Session, error) {
	return runtime.OpenSession(ctx, cfg)
}

func ListSessions(vaultRoot string) ([]SessionSummary, error) {
	return runtime.ListSessions(vaultRoot)
}

func LoadHistoryMessages(vaultRoot, sessionID string) ([]tx.SessionEntry, error) {
	return runtime.LoadHistoryMessages(vaultRoot, sessionID)
}

func OpenAuthStore(path string) (*AuthStore, error) {
	return auth.OpenStore(path)
}

func OpenDefaultAuthStore() (*AuthStore, error) {
	return auth.OpenDefaultStore()
}

func AuthCatalog() []ProviderSpec {
	return auth.Catalog()
}

func AuthLoginGroups() []ProviderGroup {
	return auth.LoginGroups()
}

func ContextWindowFor(dialect ModelDialect, modelID string) int {
	return model.ContextWindowFor(dialect, modelID)
}

func SupportsThinking(modelID string) bool {
	return model.SupportsThinking(modelID)
}

func NewAsterCoreHost(doc *LiveDocument, gate *HarnessGate) *Host {
	return astercorehost.NewHost(doc, gate)
}

func NewStandaloneHost(doc *LiveDocument, gate *HarnessGate) *Host {
	return standalone.NewHost(doc, gate)
}

func NewModel(cfg ModelConfig) (*model.Adapter, error) {
	return model.NewAdapter(cfg)
}

func DefaultModelProfile(dialect ModelDialect, modelName string) ModelProfile {
	return model.DefaultProfile(dialect, modelName)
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
