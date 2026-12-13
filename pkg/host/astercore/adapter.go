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
	_ host.SceneStoreHost = (*coreHost)(nil)
	_ host.WorkspaceHost  = (*coreHost)(nil)
)

// sceneJSON renders SnapshotJSON enriched with spec exprs/transfers so the
// result is both evaluatable for display and recomposable via
// ComposeInteractiveScene (raw SnapshotJSON drops exprs and cannot recompose).
func sceneJSON(sc *asterviz.InteractiveScene) (string, error) {
	snap, err := sc.SnapshotJSON()
	if err != nil {
		return "", err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(snap, &m); err != nil {
		return "", err
	}
	set := func(k string, v any) {
		b, _ := json.Marshal(v)
		m[k] = b
	}
	set("id", sc.SceneID)
	// Merge derived decls (expr) with results (formatted/value).
	derived := make([]map[string]json.RawMessage, 0, len(sc.Spec.Derived))
	resByID := map[string]asterviz.DerivedResult{}
	for _, r := range sc.Derived {
		resByID[r.ID] = r
	}
	for _, d := range sc.Spec.Derived {
		b, _ := json.Marshal(d)
		var mm map[string]json.RawMessage
		_ = json.Unmarshal(b, &mm)
		if r, ok := resByID[d.ID]; ok {
			rb, _ := json.Marshal(r)
			var rm map[string]json.RawMessage
			_ = json.Unmarshal(rb, &rm)
			for k, v := range rm {
				mm[k] = v
			}
		}
		derived = append(derived, mm)
	}
	set("derived", derived)
	constraints := make([]map[string]json.RawMessage, 0, len(sc.Spec.Constraints))
	cresByID := map[string]asterviz.ConstraintResult{}
	for _, r := range sc.Constraints {
		cresByID[r.ID] = r
	}
	for _, c := range sc.Spec.Constraints {
		b, _ := json.Marshal(c)
		var mm map[string]json.RawMessage
		_ = json.Unmarshal(b, &mm)
		if r, ok := cresByID[c.ID]; ok {
			rb, _ := json.Marshal(r)
			var rm map[string]json.RawMessage
			_ = json.Unmarshal(rb, &rm)
			for k, v := range rm {
				mm[k] = v
			}
		}
		constraints = append(constraints, mm)
	}
	set("constraints", constraints)
	if len(sc.Spec.Transfers) > 0 {
		set("transfers", sc.Spec.Transfers)
	}
	if len(sc.Spec.Annotations) > 0 {
		set("annotations", sc.Spec.Annotations)
	}
	if sc.Spec.Version != "" {
		set("version", sc.Spec.Version)
	}
	if sc.Spec.Subtitle != "" {
		set("subtitle", sc.Spec.Subtitle)
	}
	if sc.Spec.Precision != "" {
		set("precision", sc.Spec.Precision)
	}
	if sc.Spec.SummaryNote != "" {
		set("summary_note", sc.Spec.SummaryNote)
	}
	out, err := json.MarshalIndent(m, "", "  ")
	return string(out), err
}

func (h *coreHost) SnapshotScenes() ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.scenes) == 0 {
		return nil, nil
	}
	m := make(map[string]json.RawMessage, len(h.scenes))
	for id, sc := range h.scenes {
		s, err := sceneJSON(sc)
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
	if gate != nil && gate.ApplyFn == nil {
		gate.ApplyFn = ApplyOps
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
// operations in order. Contiguous astercmd operations are batched together so
// intra-batch client_ref references (e.g. group.create -> plate.assign_wells)
// resolve natively in-process without any CLI subprocess.
func ApplyOps(src string, ops []tx.EditOp, modeLab bool) (string, error) {
	if modeLab && len(ops) == 0 {
		return "", tx.ErrModeLabShield
	}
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
						return "", fmt.Errorf("%w: %s", tx.ErrModeLabShield, res.Error.Message)
					}
					return "", fmt.Errorf("astercmd [%s] %s: %s", res.Error.Code, res.Error.CommandID, res.Error.Message)
				}
				return "", fmt.Errorf("astercmd batch failed")
			}
			working = res.NextSource
			i = j
			continue
		}
		if modeLab {
			return "", tx.ErrModeLabShield
		}
		var err error
		working, err = tx.ApplyHybridEdit(working, []tx.EditOp{ops[i]})
		if err != nil {
			return "", err
		}
		i++
	}
	return working, nil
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
	reg := asterdoc.BuiltinRegistry()
	descs := reg.Descriptors()
	items := make([]map[string]any, 0, len(descs))
	for _, d := range descs {
		items = append(items, map[string]any{
			"name":        d.Kind,
			"schema":      d.Schema,
			"category":    d.Category,
			"description": d.Description,
		})
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *coreHost) Schema(component string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(component))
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

func (h *coreHost) Compose(sceneID string, specJSON json.RawMessage) (string, error) {
	sc, err := asterviz.ComposeInteractiveScene(sceneID, specJSON)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.scenes[sceneID] = sc
	return sceneJSON(sc)
}

func (h *coreHost) Patch(sceneID, inputID string, value float64) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sc := h.scenes[sceneID]; sc != nil {
		if err := sc.PatchInput(inputID, value); err != nil {
			return "", err
		}
		return sceneJSON(sc)
	}
	return h.fallback.Viz.Patch(sceneID, inputID, value)
}

func (h *coreHost) CompileToAsterML(sceneID string) (string, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if sc := h.scenes[sceneID]; sc != nil {
		return sc.CompileToAsterML()
	}
	return h.fallback.Viz.CompileToAsterML(sceneID)
}
