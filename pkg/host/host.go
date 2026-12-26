// Package host defines the authoritative Host Capability Interfaces.
//
// In production the AsterLab application injects implementations of these
// interfaces into the core; in CLI/tests the Standalone Host
// (pkg/host/standalone) provides implementations backed by the in-repo
// pkg/asterml, pkg/scimath and pkg/tx packages. Core code depends only on
// these interfaces, never on a concrete host.
package host

import (
	"context"
	"encoding/json"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

// QuantityInput is a host-supplied quantity: a value plus its unit.
type QuantityInput struct {
	Value float64
	Unit  string
}

// ComputeResult is the outcome of evaluating an expression against
// QuantityInputs. Formatted renders Base in the requested display unit,
// Dim is the resulting dimension (scimath.Dim.String()).
type ComputeResult struct {
	Formatted string
	Base      float64
	Dim       string
}

// DocumentHost abstracts document access, inspection and transactional
// editing of the live document.
type DocumentHost interface {
	Path() string
	DiskHash() string
	Dirty() bool
	ModeLab() bool
	RefreshContext() (tx.ContextNotice, error)
	Inspect(uri string) (string, error)
	PreviewEdit(expectedHash string, ops []tx.EditOp) (string, error)
	CommitEdit(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error)
	Recover() (int, error)
}

// ComputeHost evaluates quantity-aware expressions.
type ComputeHost interface {
	Eval(expr string, vars map[string]QuantityInput, displayUnit string) (ComputeResult, error)
}

// VizHost manages declarative scientific scenes: catalog/schema lookup,
// composition, local patching and compilation back to AsterML.
type VizHost interface {
	Catalog() (string, error)
	Schema(component string) (string, error)
	Compose(sceneID string, specJSON json.RawMessage) (string, error)
	Patch(sceneID, inputID string, value float64) (string, error)
	CompileToAsterML(sceneID string) (string, error)
}

// StateVizHost is an optional VizHost extension for typed state patching
// (number, quantity, bool, enum, selection, collection).
type StateVizHost interface {
	PatchState(sceneID, stateID string, value any) (string, error)
}

// SceneStoreHost is an optional VizHost extension: snapshot/restore live
// scenes across process restarts (raw values are JSON snapshots).
type SceneStoreHost interface {
	SnapshotScenes() ([]byte, error)
	RestoreScenes(raw []byte) error
}

// SceneMutateHost is an optional VizHost extension: replace/recompose a live
// scene from a full snapshot JSON (e.g. direct UI edits).
type SceneMutateHost interface {
	ReplaceSceneSnapshot(sceneID string, snapshotJSON []byte) (string, error)
}

// SceneIRHost is an optional VizHost extension providing canonical DocumentIR
// readback and optimistic-concurrency ID-addressed patch application.
type SceneIRHost interface {
	GetSceneIR(sceneID string) (string, error)
	ApplyScenePatch(sceneID string, patchBatchJSON string) (string, error)
}

// WorkspaceHost provides read-only access to built-in laboratory workspace
// subsystems (calendar, pantry/reagents, vivarium, active timers, vault index)
// and in-process astercmd command discovery (cmd://).
type WorkspaceHost interface {
	ReadWorkspace(uri string, query string, offset, limit int) (string, error)
}

// WorkspaceMutateHost is an optional WorkspaceHost extension providing
// symmetric preview/commit mutations for AsterLab workspace schemes
// (pantry://, vivarium://, calendar://, timer://, run://, app://, cfg://).
type WorkspaceMutateHost interface {
	PrepareWorkspaceEdit(uri string, argsJSON string) (diffPreview string, autoApprove bool, err error)
	CommitWorkspaceEdit(uri string, argsJSON string) (string, error)
}

// ActionRequest represents a domain-scoped application control request
// dispatched through the `act(action, target, params)` primitive.
type ActionRequest struct {
	Action string         `json:"action"`
	Target string         `json:"target"`
	Params map[string]any `json:"params,omitempty"`
}

// WorkspaceEditPrepared is the pure-JSON prepared state returned by
// WorkspaceActionHost.PrepareWorkspaceAction for human preview & checkpointing
// before CommitWorkspaceAction executes.
type WorkspaceEditPrepared struct {
	Action          string         `json:"action"`
	Target          string         `json:"target,omitempty"`
	Summary         string         `json:"summary,omitempty"`
	DiffPreview     string         `json:"diff_preview,omitempty"`
	AutoApprove     bool           `json:"auto_approve,omitempty"`
	RequireApproval bool           `json:"require_approval,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
	Token           string         `json:"token,omitempty"`
}

// WorkspaceEditResult is the structured JSON outcome returned by
// WorkspaceActionHost.CommitWorkspaceAction.
type WorkspaceEditResult struct {
	OK          bool           `json:"ok"`
	Action      string         `json:"action"`
	Target      string         `json:"target,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	AffectedIDs []string       `json:"affected_ids,omitempty"`
	Data        map[string]any `json:"data,omitempty"`
	Warnings    []string       `json:"warnings,omitempty"`
}

// WorkspaceActionHost is an additive optional WorkspaceHost extension providing
// two-phase prepare/commit execution for domain-scoped `act(...)` actions.
type WorkspaceActionHost interface {
	PrepareWorkspaceAction(ctx context.Context, req ActionRequest) (*WorkspaceEditPrepared, error)
	CommitWorkspaceAction(ctx context.Context, prepared *WorkspaceEditPrepared) (*WorkspaceEditResult, error)
}

// Host bundles the capability interfaces injected into the core.
type Host struct {
	Docs      DocumentHost
	Compute   ComputeHost
	Viz       VizHost
	Workspace WorkspaceHost
}
