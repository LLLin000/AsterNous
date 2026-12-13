// Package astercore provides the production Host Capability adapter backed by
// the authoritative github.com/LLLin000/astercore scientific kernel
// (asterdoc, scimath, asterviz) combined with AsterNous's transactional
// LiveDocument and HarnessGate.
package astercore

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/LLLin000/astercore/asterdoc"
	"github.com/LLLin000/astercore/asterviz"
	corescimath "github.com/LLLin000/astercore/scimath"

	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/host/standalone"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type coreHost struct {
	doc      *tx.LiveDocument
	gate     *tx.HarnessGate
	fallback *host.Host
}

var (
	_ host.DocumentHost = (*coreHost)(nil)
	_ host.ComputeHost  = (*coreHost)(nil)
	_ host.VizHost      = (*coreHost)(nil)
)

// NewHost returns a host.Host backed by the authoritative astercore scientific
// kernel (asterdoc, scimath, asterviz) and doc/gate for transactional edits.
func NewHost(doc *tx.LiveDocument, gate *tx.HarnessGate) *host.Host {
	h := &coreHost{
		doc:      doc,
		gate:     gate,
		fallback: standalone.NewHost(doc, gate),
	}
	return &host.Host{Docs: h, Compute: h, Viz: h}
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
		if cur := tx.SHA256Hex([]byte(src)); cur != expectedHash {
			return "", fmt.Errorf("%w: disk=%s expected=%s", tx.ErrConflict, shortHash(cur), shortHash(expectedHash))
		}
	}
	next, err := tx.ApplyHybridEdit(src, ops)
	if err != nil {
		return "", err
	}
	return tx.UnifiedDiff(src, next, h.doc.Path), nil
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
	if res, err := h.fallback.Compute.Eval(expr, vars, displayUnit); err == nil {
		return res, nil
	} else if len(vars) > 0 {
		// Try astercore/scimath scalar evaluation (e.g. LaTeX formulas without inline units).
		scalars := make(map[string]float64, len(vars))
		for k, v := range vars {
			scalars[k] = v.Value
		}
		if val, cerr := corescimath.Eval(expr, scalars); cerr == nil {
			return host.ComputeResult{
				Formatted: corescimath.FormatNumber(val),
				Base:      val,
				Dim:       "scalar",
			}, nil
		}
		return host.ComputeResult{}, err
	} else if val, cerr := corescimath.Eval(expr, nil); cerr == nil {
		return host.ComputeResult{
			Formatted: corescimath.FormatNumber(val),
			Base:      val,
			Dim:       "scalar",
		}, nil
	} else {
		return host.ComputeResult{}, err
	}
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
	// If the caller supplied a full declarative asterviz.SceneSpec, validate it
	// through the authoritative astercore/asterviz validator.
	var probe struct {
		Nodes []any `json:"nodes"`
	}
	if json.Unmarshal(specJSON, &probe) == nil && len(probe.Nodes) > 0 {
		spec, err := asterviz.ParseDeclarativeSceneStrict(specJSON)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{
			"engine":   "astercore/asterviz",
			"scene_id": sceneID,
			"title":    spec.Title,
			"nodes":    len(spec.Nodes),
		})
		return string(b), nil
	}
	return h.fallback.Viz.Compose(sceneID, specJSON)
}

func (h *coreHost) Patch(sceneID, inputID string, value float64) (string, error) {
	return h.fallback.Viz.Patch(sceneID, inputID, value)
}

func (h *coreHost) CompileToAsterML(sceneID string) (string, error) {
	return h.fallback.Viz.CompileToAsterML(sceneID)
}
