// Package standalone is the Standalone / Mock Host: it wraps pkg/asterml,
// pkg/scimath and pkg/tx behind the host.Host capability interfaces for
// isolated CLI use and testing.
//
// It is intentionally NOT a production second scientific core. In
// production the AsterLab application injects its own implementations of
// host.DocumentHost, host.ComputeHost and host.VizHost; this package only
// exists so the core can run without AsterLab.
package standalone

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/scimath"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type standaloneHost struct {
	doc    *tx.LiveDocument
	gate   *tx.HarnessGate
	mu     sync.Mutex
	scenes map[string]*scimath.RuntimeScene
}

var (
	_ host.DocumentHost = (*standaloneHost)(nil)
	_ host.ComputeHost  = (*standaloneHost)(nil)
	_ host.VizHost      = (*standaloneHost)(nil)
)

// NewHost returns the standalone host bundle backed by doc and gate.
// A nil gate disables transactional commits (PreviewEdit and Inspect still
// work); a nil doc disables all document operations.
func NewHost(doc *tx.LiveDocument, gate *tx.HarnessGate) *host.Host {
	h := &standaloneHost{doc: doc, gate: gate, scenes: map[string]*scimath.RuntimeScene{}}
	return &host.Host{Docs: h, Compute: h, Viz: h}
}

// --- DocumentHost ---

func (h *standaloneHost) Path() string {
	if h.doc == nil {
		return ""
	}
	return h.doc.Path
}

func (h *standaloneHost) DiskHash() string {
	if h.doc == nil {
		return ""
	}
	return h.doc.DiskHash
}

func (h *standaloneHost) Dirty() bool {
	return h.doc != nil && h.doc.Dirty
}

func (h *standaloneHost) ModeLab() bool {
	return h.gate != nil && h.gate.ModeLab
}

func (h *standaloneHost) RefreshContext() (tx.ContextNotice, error) {
	if h.doc == nil {
		return tx.ContextNotice{}, fmt.Errorf("standalone host: nil document")
	}
	return h.doc.RefreshContext()
}

func (h *standaloneHost) Inspect(uri string) (string, error) {
	if h.doc == nil {
		return "", fmt.Errorf("standalone host: nil document")
	}
	return asterml.ReadURI(h.doc.Buffer, uri)
}

func (h *standaloneHost) PreviewEdit(expectedHash string, ops []tx.EditOp) (string, error) {
	if h.doc == nil {
		return "", fmt.Errorf("standalone host: nil document")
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

func (h *standaloneHost) CommitEdit(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	if h.doc == nil {
		return tx.CommitResult{}, fmt.Errorf("standalone host: nil document")
	}
	if h.gate == nil {
		return tx.CommitResult{}, fmt.Errorf("standalone host: nil harness gate")
	}
	prevApprove := h.gate.ApproveFn
	if prevApprove == nil {
		h.gate.ApproveFn = func(string) bool { return true }
		defer func() { h.gate.ApproveFn = prevApprove }()
	}
	return h.gate.ExecuteEdit(h.doc, expectedHash, idempotencyKey, ops)
}

func (h *standaloneHost) Recover() (int, error) {
	if h.gate == nil {
		return 0, nil
	}
	return h.gate.Recover()
}

func (h *standaloneHost) currentSource() string {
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

func (h *standaloneHost) Eval(expr string, vars map[string]host.QuantityInput, displayUnit string) (host.ComputeResult, error) {
	qvars := make(map[string]scimath.Quantity, len(vars))
	for name, in := range vars {
		q, err := scimath.NewQuantity(in.Value, in.Unit)
		if err != nil {
			return host.ComputeResult{}, fmt.Errorf("var %s: %w", name, err)
		}
		qvars[name] = q
	}
	q, err := scimath.Eval(expr, qvars)
	if err != nil {
		return host.ComputeResult{}, err
	}
	formatted := ""
	if displayUnit != "" {
		f, err := q.Format(displayUnit)
		if err != nil {
			return host.ComputeResult{}, err
		}
		formatted = f
	} else if f, err := q.Format(""); err == nil {
		formatted = f
	} else {
		formatted = strconv.FormatFloat(q.Base, 'g', -1, 64)
	}
	return host.ComputeResult{Formatted: formatted, Base: q.Base, Dim: q.Dim.String()}, nil
}

// --- VizHost ---

func (h *standaloneHost) Catalog() (string, error) {
	catalog := []map[string]any{
		{"name": "calculator", "description": "quantity calculator: inputs, derived exprs with display_unit, constraints"},
		{"name": "group_table", "description": "experimental groups and replicate counts"},
		{"name": "plate", "description": "well plate assignments (96-well per plate; multi-plate P2:A01 beyond 96)"},
		{"name": "timer", "description": "timed protocol step with duration and start time"},
	}
	b, err := json.Marshal(catalog)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *standaloneHost) Schema(component string) (string, error) {
	if strings.TrimSpace(component) == "" {
		b, err := asterviz.InteractiveSceneSchemaJSON()
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	schemas := map[string]map[string]any{
		"calculator": {
			"component":   "calculator",
			"description": "inputs, derived expressions and constraints evaluated locally with 0 LLM calls",
			"fields":      []string{"id", "inputs", "derived", "constraints", "outputs"},
			"derived":     []string{"id", "label", "expr", "display_unit"},
			"constraints": []string{"id", "expr", "message"},
			"inputs":      []string{"id", "label", "value", "unit"},
		},
		"plate": {
			"component":   "plate",
			"description": "well assignments, 96 wells per plate, multi-plate wells named P2:A01",
			"fields":      []string{"id", "format", "assignments"},
		},
		"group_table": {
			"component":   "group_table",
			"description": "experimental groups and replicate counts",
			"fields":      []string{"id", "title", "columns", "rows"},
		},
		"timer": {
			"component":   "timer",
			"description": "timed protocol step",
			"fields":      []string{"id", "duration", "start"},
		},
	}
	s, ok := schemas[strings.ToLower(strings.TrimSpace(component))]
	if !ok {
		return "", fmt.Errorf("unknown component %q", component)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *standaloneHost) Compose(sceneID string, specJSON json.RawMessage) (string, error) {
	if len(specJSON) == 0 {
		return "", fmt.Errorf("compose requires a scene spec")
	}
	spec, err := decodeSceneSpec(specJSON)
	if err != nil {
		return "", err
	}
	id := sceneID
	if id == "" {
		id = spec.ID
	}
	if id == "" {
		return "", fmt.Errorf("compose requires a scene_id or spec id")
	}
	if spec.ID == "" {
		spec.ID = id
	}
	rs, err := scimath.NewRuntimeScene(spec)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.scenes == nil {
		h.scenes = map[string]*scimath.RuntimeScene{}
	}
	h.scenes[id] = rs
	if spec.ID != id {
		h.scenes[spec.ID] = rs
	}
	return sceneSummary(id, rs), nil
}

func (h *standaloneHost) Patch(sceneID, inputID string, value float64) (string, error) {
	rs, err := h.scene(sceneID)
	if err != nil {
		return "", err
	}
	if err := rs.Patch(inputID, value); err != nil {
		return "", err
	}
	return sceneSummary(sceneID, rs), nil
}

func (h *standaloneHost) CompileToAsterML(sceneID string) (string, error) {
	rs, err := h.scene(sceneID)
	if err != nil {
		return "", err
	}
	return rs.CompileToAsterML(), nil
}

func (h *standaloneHost) scene(sceneID string) (*scimath.RuntimeScene, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rs, ok := h.scenes[sceneID]
	if !ok {
		return nil, fmt.Errorf("unknown scene_id %q", sceneID)
	}
	return rs, nil
}

func sceneSummary(sceneID string, rs *scimath.RuntimeScene) string {
	b, _ := json.Marshal(map[string]any{
		"scene_id":   sceneID,
		"formatted":  rs.LastEval.Formatted,
		"violations": rs.LastEval.Violations,
		"wells":      len(rs.LastEval.Wells),
	})
	return string(b)
}

// decodeSceneSpec accepts both Go-field-name JSON ("ID", "DisplayUnit", as
// produced by marshaling scimath.SceneSpec) and snake_case JSON ("id",
// "display_unit"), preferring snake_case values for display_unit which the
// Go-style unmarshal cannot match.
func decodeSceneSpec(specJSON json.RawMessage) (scimath.SceneSpec, error) {
	var spec scimath.SceneSpec
	if err := json.Unmarshal(specJSON, &spec); err != nil {
		return scimath.SceneSpec{}, err
	}
	var snake struct {
		ID     string   `json:"id"`
		Title  string   `json:"title"`
		Groups []string `json:"groups"`
		Inputs []struct {
			ID    string  `json:"id"`
			Label string  `json:"label"`
			Value float64 `json:"value"`
			Unit  string  `json:"unit"`
		} `json:"inputs"`
		Derived []struct {
			ID          string `json:"id"`
			Label       string `json:"label"`
			Expr        string `json:"expr"`
			DisplayUnit string `json:"display_unit"`
		} `json:"derived"`
		Constraints []struct {
			ID      string `json:"id"`
			Expr    string `json:"expr"`
			Message string `json:"message"`
		} `json:"constraints"`
	}
	if err := json.Unmarshal(specJSON, &snake); err != nil {
		return scimath.SceneSpec{}, err
	}
	if spec.ID == "" {
		spec.ID = snake.ID
	}
	if spec.Title == "" {
		spec.Title = snake.Title
	}
	if len(spec.Groups) == 0 {
		spec.Groups = snake.Groups
	}
	if len(spec.Inputs) == 0 {
		for _, in := range snake.Inputs {
			spec.Inputs = append(spec.Inputs, scimath.InputDecl{ID: in.ID, Label: in.Label, Value: in.Value, Unit: in.Unit})
		}
	} else {
		for i := range spec.Inputs {
			if len(snake.Inputs) > i {
				if spec.Inputs[i].Label == "" {
					spec.Inputs[i].Label = snake.Inputs[i].Label
				}
				if spec.Inputs[i].Unit == "" {
					spec.Inputs[i].Unit = snake.Inputs[i].Unit
				}
			}
		}
	}
	if len(spec.Derived) == 0 {
		for _, d := range snake.Derived {
			spec.Derived = append(spec.Derived, scimath.DerivedDecl{ID: d.ID, Label: d.Label, Expr: d.Expr, DisplayUnit: d.DisplayUnit})
		}
	} else {
		for i := range spec.Derived {
			if len(snake.Derived) > i {
				if spec.Derived[i].Label == "" {
					spec.Derived[i].Label = snake.Derived[i].Label
				}
				if spec.Derived[i].DisplayUnit == "" {
					spec.Derived[i].DisplayUnit = snake.Derived[i].DisplayUnit
				}
				if spec.Derived[i].Expr == "" {
					spec.Derived[i].Expr = snake.Derived[i].Expr
				}
			}
		}
	}
	if len(spec.Constraints) == 0 {
		for _, c := range snake.Constraints {
			spec.Constraints = append(spec.Constraints, scimath.ConstraintDecl{ID: c.ID, Expr: c.Expr, Message: c.Message})
		}
	} else {
		for i := range spec.Constraints {
			if len(snake.Constraints) > i {
				if spec.Constraints[i].Expr == "" {
					spec.Constraints[i].Expr = snake.Constraints[i].Expr
				}
				if spec.Constraints[i].Message == "" {
					spec.Constraints[i].Message = snake.Constraints[i].Message
				}
			}
		}
	}
	return spec, nil
}
