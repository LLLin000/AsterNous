// Package astercore provides the production Host Capability adapter backed by
// the authoritative github.com/LLLin000/AsterCore scientific kernel
// (asterdoc, scimath, asterviz) combined with AsterNous's transactional
// LiveDocument and HarnessGate.
package astercore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LLLin000/AsterCore/astercmd"
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/asterviz"
	corescimath "github.com/LLLin000/AsterCore/scimath"

	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/host/standalone"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type coreHost struct {
	doc      *tx.LiveDocument
	gate     *tx.HarnessGate
	fallback *host.Host
	mu       sync.RWMutex
	scenes   map[string]*asterviz.InteractiveScene
}

var (
	_ host.DocumentHost   = (*coreHost)(nil)
	_ host.ComputeHost    = (*coreHost)(nil)
	_ host.VizHost        = (*coreHost)(nil)
	_ host.StateVizHost   = (*coreHost)(nil)
	_ host.SceneStoreHost = (*coreHost)(nil)
	_ host.SceneMutateHost = (*coreHost)(nil)
	_ host.WorkspaceHost  = (*coreHost)(nil)
)

func (h *coreHost) SnapshotScenes() ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.scenes) == 0 {
		return nil, nil
	}
	m := make(map[string]json.RawMessage, len(h.scenes))
	for id, sc := range h.scenes {
		s, err := sc.SnapshotJSON()
		if err != nil {
			return nil, err
		}
		m[id] = json.RawMessage(s)
	}
	return json.Marshal(m)
}

func (h *coreHost) RestoreScenes(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.scenes == nil {
		h.scenes = make(map[string]*asterviz.InteractiveScene)
	}
	for id, spec := range m {
		sc, err := asterviz.ComposeInteractiveScene(id, spec)
		if err != nil {
			return fmt.Errorf("restore scene %s: %w", id, err)
		}
		h.scenes[id] = sc
	}
	return nil
}

// NewHost returns a host.Host backed by the authoritative astercore scientific
// kernel (asterdoc, scimath, asterviz) and doc/gate for transactional edits.
func NewHost(doc *tx.LiveDocument, gate *tx.HarnessGate) *host.Host {
	if gate != nil {
		if gate.ApplyMetaFn == nil {
			gate.ApplyMetaFn = ApplyOpsWithMeta
		}
		if gate.ApplyFn == nil {
			gate.ApplyFn = ApplyOps
		}
	}
	h := &coreHost{
		doc:      doc,
		gate:     gate,
		fallback: standalone.NewHost(doc, gate),
		scenes:   make(map[string]*asterviz.InteractiveScene),
	}
	return &host.Host{Docs: h, Compute: h, Viz: h, Workspace: h}
}

// --- DocumentHost ---

func (h *coreHost) Path() string {
	if h.doc == nil {
		return ""
	}
	return h.doc.Path
}

func (h *coreHost) DiskHash() string {
	if h.doc == nil {
		return ""
	}
	return h.doc.DiskHash
}

func (h *coreHost) Dirty() bool {
	return h.doc != nil && h.doc.Dirty
}

func (h *coreHost) ModeLab() bool {
	return h.gate != nil && h.gate.ModeLab
}

func (h *coreHost) RefreshContext() (tx.ContextNotice, error) {
	if h.doc == nil {
		return tx.ContextNotice{}, fmt.Errorf("astercore host: nil document")
	}
	return h.doc.RefreshContext()
}

func (h *coreHost) Inspect(uri string) (string, error) {
	if h.doc == nil {
		return "", fmt.Errorf("astercore host: nil document")
	}
	src := h.doc.Buffer
	if strings.TrimSuffix(uri, "/") == "asterml://current/raw" {
		return asterml.ReadURI(src, uri)
	}
	doc, err := asterdoc.Parse(src)
	if err != nil {
		// Graceful fallback for informal markdown/fenced drafts without full AsterML frontmatter.
		return asterml.ReadURI(src, uri)
	}
	graph := asterdoc.BuildSciGraph(doc)
	meta := asterdoc.InspectExperiment(src, nil)
	diags := asterdoc.DiagnoseDocument(doc, graph)
	warnings := asterdoc.CrossModuleWarnings(doc)

	switch uri {
	case "asterml://current/objects":
		b, _ := json.MarshalIndent(map[string]any{
			"engine":     "astercore",
			"modules":    len(doc.Modules),
			"containers": len(graph.Containers),
			"groups":     len(graph.Groups),
			"reagents":   len(graph.Reagents),
			"meta":       meta,
		}, "", "  ")
		return string(b), nil
	case "asterml://current/graph":
		b, _ := json.MarshalIndent(map[string]any{
			"engine":       "astercore",
			"modules":      graph.Modules,
			"groups":       graph.Groups,
			"containers":   graph.Containers,
			"reagents":     graph.Reagents,
			"calc_outputs": graph.CalcOutputs,
		}, "", "  ")
		return string(b), nil
	case "asterml://current/schedule":
		b, _ := json.MarshalIndent(map[string]any{
			"engine": "astercore",
			"steps":  graph.Steps,
		}, "", "  ")
		return string(b), nil
	case "asterml://current/assess":
		b, _ := json.MarshalIndent(map[string]any{
			"engine":      "astercore",
			"diagnostics": diags,
			"warnings":    warnings,
			"readiness":   meta,
		}, "", "  ")
		return string(b), nil
	default:
		return asterml.ReadURI(src, uri)
	}
}

func (h *coreHost) PreviewEdit(expectedHash string, ops []tx.EditOp) (string, error) {
	if h.doc == nil {
		return "", fmt.Errorf("astercore host: nil document")
	}
	src := h.currentSource()
	if expectedHash != "" {
		if cur := tx.SHA256Hex([]byte(src)); tx.NormalizeHash(cur) != tx.NormalizeHash(expectedHash) {
			return "", fmt.Errorf("%w: disk=%s expected=%s", tx.ErrConflict, shortHash(cur), shortHash(expectedHash))
		}
	}
	next, err := ApplyOps(src, ops, h.ModeLab())
	if err != nil {
		return "", err
	}
	return tx.UnifiedDiff(src, next, h.doc.Path), nil
}

// ApplyOps executes mixed semantic astercmd operations and surgical hybrid text
// operations in order.
func ApplyOps(src string, ops []tx.EditOp, modeLab bool) (string, error) {
	res, err := ApplyOpsWithMeta(src, ops, modeLab)
	if err != nil {
		return "", err
	}
	return res.NextSource, nil
}

// ApplyOpsWithMeta executes mixed semantic astercmd operations and surgical
// hybrid text operations in order, returning NextSource plus CreatedIDs,
// AffectedIDs, and DiffSummary aggregated from astercmd.ExecuteBatch.
func ApplyOpsWithMeta(src string, ops []tx.EditOp, modeLab bool) (tx.ApplyResult, error) {
	if modeLab && len(ops) == 0 {
		return tx.ApplyResult{}, tx.ErrModeLabShield
	}
	out := tx.ApplyResult{
		NextSource: src,
		CreatedIDs: map[string]string{},
	}
	affectedSeen := map[string]bool{}
	working := src
	mode := astercmd.ModeEdit
	if modeLab {
		mode = astercmd.ModeLab
	}
	for i := 0; i < len(ops); {
		if ops[i].CommandID != "" {
			j := i
			batchOps := make([]astercmd.Operation, 0, 4)
			for j < len(ops) && ops[j].CommandID != "" {
				batchOps = append(batchOps, astercmd.Operation{
					CommandID: ops[j].CommandID,
					Args:      ops[j].Args,
					ClientRef: ops[j].ClientRef,
				})
				j++
			}
			res := astercmd.ExecuteBatch(working, astercmd.BatchRequest{
				Mode:       mode,
				Operations: batchOps,
			})
			if !res.OK {
				if res.Error != nil {
					if res.Error.Code == "MODE_BLOCKED" {
						return tx.ApplyResult{}, fmt.Errorf("%w: %s", tx.ErrModeLabShield, res.Error.Message)
					}
					return tx.ApplyResult{}, fmt.Errorf("astercmd [%s] %s: %s", res.Error.Code, res.Error.CommandID, res.Error.Message)
				}
				return tx.ApplyResult{}, fmt.Errorf("astercmd batch failed")
			}
			working = res.NextSource
			for k, v := range res.CreatedIDs {
				out.CreatedIDs[k] = v
			}
			for _, id := range res.AffectedIDs {
				if id != "" && !affectedSeen[id] {
					affectedSeen[id] = true
					out.AffectedIDs = append(out.AffectedIDs, id)
				}
			}
			out.DiffSummary = append(out.DiffSummary, res.DiffSummary...)
			i = j
			continue
		}
		if modeLab {
			return tx.ApplyResult{}, tx.ErrModeLabShield
		}
		var err error
		working, err = tx.ApplyHybridEdit(working, []tx.EditOp{ops[i]})
		if err != nil {
			return tx.ApplyResult{}, err
		}
		i++
	}
	out.NextSource = working
	return out, nil
}

func (h *coreHost) vaultRoot() string {
	if h.gate != nil && h.gate.WALPath != "" {
		// WALPath is <vaultRoot>/.asterlab/tx/wal.jsonl
		dir := filepath.Dir(filepath.Dir(filepath.Dir(h.gate.WALPath)))
		if dir != "" && dir != "." {
			return dir
		}
	}
	if h.doc != nil && h.doc.Path != "" {
		return filepath.Dir(h.doc.Path)
	}
	return ""
}

func (h *coreHost) CommitEdit(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	if h.doc == nil {
		return tx.CommitResult{}, fmt.Errorf("astercore host: nil document")
	}
	if h.gate == nil {
		return tx.CommitResult{}, fmt.Errorf("astercore host: nil harness gate")
	}
	prevApprove := h.gate.ApproveFn
	if prevApprove == nil {
		h.gate.ApproveFn = func(string) bool { return true }
		defer func() { h.gate.ApproveFn = prevApprove }()
	}
	return h.gate.ExecuteEdit(h.doc, expectedHash, idempotencyKey, ops)
}

func (h *coreHost) Recover() (int, error) {
	if h.gate == nil {
		return 0, nil
	}
	return h.gate.Recover()
}

func (h *coreHost) currentSource() string {
	if h.doc.Path != "" {
		if b, err := os.ReadFile(h.doc.Path); err == nil {
			return string(b)
		}
	}
	return h.doc.Buffer
}

func shortHash(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// --- ComputeHost ---

func (h *coreHost) Eval(expr string, vars map[string]host.QuantityInput, displayUnit string) (host.ComputeResult, error) {
	qVars := make(map[string]corescimath.Quantity, len(vars))
	scalars := make(map[string]float64, len(vars))
	hasUnits := false
	for name, v := range vars {
		q, err := corescimath.NewQuantity(v.Value, v.Unit)
		if err != nil {
			return host.ComputeResult{}, err
		}
		qVars[name] = q
		scalars[name] = v.Value
		hasUnits = hasUnits || v.Unit != ""
	}
	q, err := corescimath.EvalQuantity(expr, qVars)
	if err == nil {
		targetUnit := displayUnit
		if targetUnit == "" {
			targetUnit = q.DisplayUnit
		}
		formatted, err := corescimath.FormatQuantity(q, targetUnit)
		if err != nil {
			return host.ComputeResult{}, err
		}
		return host.ComputeResult{Formatted: formatted, Base: q.Base, Dim: q.Dim.String()}, nil
	}
	if hasUnits || displayUnit != "" || strings.Contains(strings.ToLower(err.Error()), "dimensional") || strings.Contains(strings.ToLower(err.Error()), "unit") {
		return host.ComputeResult{}, err
	}
	val, scalarErr := corescimath.Eval(expr, scalars)
	if scalarErr != nil {
		return host.ComputeResult{}, err
	}
	return host.ComputeResult{Formatted: corescimath.FormatNumber(val), Base: val, Dim: "scalar"}, nil
}

// --- VizHost ---

func (h *coreHost) Catalog() (string, error) {
	vizCat := asterviz.BuiltinCapabilityCatalog()
	catBytes, err := json.Marshal(vizCat)
	if err != nil {
		return "", err
	}
	var out map[string]any
	if err := json.Unmarshal(catBytes, &out); err != nil {
		return "", err
	}
	reg := asterdoc.BuiltinRegistry()
	descs := reg.Descriptors()
	docModules := make([]map[string]any, 0, len(descs))
	for _, d := range descs {
		docModules = append(docModules, map[string]any{
			"name":        d.Kind,
			"schema":      d.Schema,
			"category":    d.Category,
			"description": d.Description,
		})
	}
	out["doc_modules"] = docModules
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *coreHost) Schema(component string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(component))
	if want == "" {
		b, err := asterviz.InteractiveSceneSchemaJSON()
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	if b, err := asterviz.ComponentSchemaJSON(want); err == nil {
		return string(b), nil
	}
	for _, d := range asterdoc.BuiltinRegistry().Descriptors() {
		if strings.EqualFold(d.Kind, want) {
			b, err := json.Marshal(d)
			if err != nil {
				return "", err
			}
			return string(b), nil
		}
	}
	return h.fallback.Viz.Schema(component)
}

func (h *coreHost) ReplaceSceneSnapshot(sceneID string, snapshotJSON []byte) (string, error) {
	sc, err := asterviz.ComposeInteractiveScene(sceneID, snapshotJSON)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.scenes == nil {
		h.scenes = make(map[string]*asterviz.InteractiveScene)
	}
	h.scenes[sceneID] = sc
	h.mu.Unlock()
	b, err := sc.SnapshotJSON()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *coreHost) Compose(sceneID string, specJSON json.RawMessage) (string, error) {
	sc, err := asterviz.ComposeInteractiveScene(sceneID, specJSON)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.scenes[sceneID] = sc
	b, err := sc.SnapshotJSON()
	return string(b), err
}

func (h *coreHost) Patch(sceneID, inputID string, value float64) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sc := h.scenes[sceneID]; sc != nil {
		if err := sc.PatchInput(inputID, value); err != nil {
			return "", err
		}
		b, err := sc.SnapshotJSON()
		return string(b), err
	}
	return h.fallback.Viz.Patch(sceneID, inputID, value)
}

func (h *coreHost) PatchState(sceneID, stateID string, value any) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sc := h.scenes[sceneID]; sc != nil {
		if err := sc.PatchState(stateID, value); err != nil {
			return "", err
		}
		b, err := sc.SnapshotJSON()
		return string(b), err
	}
	if sv, ok := h.fallback.Viz.(host.StateVizHost); ok {
		return sv.PatchState(sceneID, stateID, value)
	}
	return "", fmt.Errorf("unknown scene_id %q", sceneID)
}

func (h *coreHost) CompileToAsterML(sceneID string) (string, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if sc := h.scenes[sceneID]; sc != nil {
		return sc.CompileToAsterML()
	}
	return h.fallback.Viz.CompileToAsterML(sceneID)
}
