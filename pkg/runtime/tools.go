package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/scimath"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type EditPromptInfo struct {
	URI          string
	ExpectedHash string
	DiffPreview  string
}

type EditInterruptState struct {
	URI            string
	ExpectedHash   string
	IdempotencyKey string
	Ops            []tx.EditOp
}

type ApprovalDecision struct {
	Approved bool
}

func init() {
	schema.Register[*EditPromptInfo]()
	schema.Register[*EditInterruptState]()
	schema.Register[*ApprovalDecision]()
}

// --- 1. read ---

type ReadTool struct {
	Router *source.Router
}

func (t *ReadTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "read",
		Desc: "Unified read over vault://, asterml://, source://, doi://, pmid://, pmc://, rrid://, pubchem://, https://",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri":     {Type: schema.String, Required: true},
			"section": {Type: schema.String},
			"offset":  {Type: schema.Integer},
			"limit":   {Type: schema.Integer},
			"query":   {Type: schema.String},
		}),
	}, nil
}

func (t *ReadTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	var req struct {
		URI     string `json:"uri"`
		Section string `json:"section"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
		Query   string `json:"query"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", err
	}
	rec, err := t.Router.Read(ctx, req.URI, source.ReadOptions{
		Section: req.Section,
		Offset:  req.Offset,
		Limit:   req.Limit,
		Query:   req.Query,
	})
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(rec)
	return string(out), err
}

// --- 2. calc ---

type CalcTool struct{}

func (t *CalcTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "calc",
		Desc: "Deterministic Quantity-Aware scientific expression evaluator",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"expr":         {Type: schema.String, Required: true},
			"display_unit": {Type: schema.String},
		}),
	}, nil
}

func (t *CalcTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	var req struct {
		Expr        string `json:"expr"`
		DisplayUnit string `json:"display_unit"`
		Vars        map[string]struct {
			Value float64 `json:"value"`
			Unit  string  `json:"unit"`
		} `json:"vars"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", err
	}
	vars := make(map[string]scimath.Quantity, len(req.Vars))
	for k, v := range req.Vars {
		q, err := scimath.NewQuantity(v.Value, v.Unit)
		if err != nil {
			return "", fmt.Errorf("var %s: %w", k, err)
		}
		vars[k] = q
	}
	q, err := scimath.Eval(req.Expr, vars)
	if err != nil {
		return "", err
	}
	formatted := fmt.Sprintf("%g (%s)", q.Base, q.Dim.String())
	if req.DisplayUnit != "" {
		f, err := q.Format(req.DisplayUnit)
		if err != nil {
			return "", err
		}
		formatted = f
	}
	b, _ := json.Marshal(map[string]any{"formatted": formatted, "base": q.Base, "dim": q.Dim.String()})
	return string(b), nil
}

// --- 3. viz ---

type VizTool struct {
	mu     sync.Mutex
	scenes map[string]*scimath.RuntimeScene
}

func NewVizTool() *VizTool {
	return &VizTool{scenes: make(map[string]*scimath.RuntimeScene)}
}

func (t *VizTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "viz",
		Desc: "AsterViz v2 declarative scientific canvas (compose, patch, compile_to)",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"action":   {Type: schema.String, Required: true},
			"scene_id": {Type: schema.String, Required: true},
		}),
	}, nil
}

func (t *VizTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	var req struct {
		Action  string             `json:"action"`
		SceneID string             `json:"scene_id"`
		Spec    *scimath.SceneSpec `json:"spec"`
		InputID string             `json:"input_id"`
		Value   float64            `json:"value"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	switch req.Action {
	case "compose":
		if req.Spec == nil {
			return "", fmt.Errorf("compose requires spec")
		}
		rs, err := scimath.NewRuntimeScene(*req.Spec)
		if err != nil {
			return "", err
		}
		t.scenes[req.SceneID] = rs
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "formatted": rs.LastEval.Formatted, "violations": rs.LastEval.Violations, "wells": len(rs.LastEval.Wells)})
		return string(b), nil
	case "patch":
		rs, ok := t.scenes[req.SceneID]
		if !ok {
			return "", fmt.Errorf("unknown scene_id %q", req.SceneID)
		}
		if err := rs.Patch(req.InputID, req.Value); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "formatted": rs.LastEval.Formatted, "violations": rs.LastEval.Violations, "wells": len(rs.LastEval.Wells)})
		return string(b), nil
	case "compile_to":
		rs, ok := t.scenes[req.SceneID]
		if !ok {
			return "", fmt.Errorf("unknown scene_id %q", req.SceneID)
		}
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "asterml": rs.CompileToAsterML()})
		return string(b), nil
	default:
		return "", fmt.Errorf("unsupported viz action %q", req.Action)
	}
}

// --- 4. edit (wrapped by Harness Gate) ---

type EditTool struct {
	Doc  *tx.LiveDocument
	Gate *tx.HarnessGate
}

func (t *EditTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "edit",
		Desc: "Surgical hybrid edit (line:hash anchor or target_id block patch) governed by Harness Gate + Intent WAL",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri":             {Type: schema.String, Required: true},
			"expected_hash":   {Type: schema.String, Required: true},
			"idempotency_key": {Type: schema.String, Required: true},
		}),
	}, nil
}

func (t *EditTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	wasInterrupted, hasState, st := tool.GetInterruptState[*EditInterruptState](ctx)
	if !wasInterrupted {
		var req struct {
			URI            string      `json:"uri"`
			ExpectedHash   string      `json:"expected_hash"`
			IdempotencyKey string      `json:"idempotency_key"`
			Ops            []tx.EditOp `json:"ops"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", err
		}
		if t.Gate.ModeLab {
			return "", tx.ErrModeLabShield
		}
		if t.Doc.Dirty {
			return "", tx.ErrUnsavedDraft
		}
		notice, err := t.Doc.RefreshContext()
		if err != nil {
			return "", err
		}
		_ = notice
		if t.Doc.DiskHash != req.ExpectedHash {
			return "", fmt.Errorf("%w: disk=%s expected=%s", tx.ErrConflict, t.Doc.DiskHash[:8], safeShort(req.ExpectedHash))
		}
		nextSrc, err := tx.ApplyHybridEdit(t.Doc.Buffer, req.Ops)
		if err != nil {
			return "", err
		}
		diff := tx.UnifiedDiff(t.Doc.Buffer, nextSrc, t.Doc.Path)
		return "", tool.StatefulInterrupt(ctx,
			&EditPromptInfo{URI: req.URI, ExpectedHash: req.ExpectedHash, DiffPreview: diff},
			&EditInterruptState{URI: req.URI, ExpectedHash: req.ExpectedHash, IdempotencyKey: req.IdempotencyKey, Ops: req.Ops},
		)
	}
	if !hasState {
		return "", fmt.Errorf("missing edit interrupt state")
	}
	isResume, hasData, ans := tool.GetResumeContext[*ApprovalDecision](ctx)
	if !isResume || !hasData || !ans.Approved {
		return "edit_declined_by_user", nil
	}
	// ApproveFn returns true here because Harness Gate already confirmed approval via ResumeWithParams.
	prevApprove := t.Gate.ApproveFn
	t.Gate.ApproveFn = func(string) bool { return true }
	res, err := t.Gate.ExecuteEdit(t.Doc, st.ExpectedHash, st.IdempotencyKey, st.Ops)
	t.Gate.ApproveFn = prevApprove
	if err != nil {
		return "", err
	}
	out, _ := json.Marshal(res)
	return string(out), nil
}

func safeShort(s string) string {
	if len(s) <= 8 {
		return s
	}
	return strings.TrimSpace(s[:8])
}
