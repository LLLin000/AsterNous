package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/host/standalone"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	"github.com/LLLin000/AsterNous/pkg/scimath"
	"github.com/LLLin000/AsterNous/pkg/skills"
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
	Ops            []tx.EditOp `gob:"-"`
	OpsJSON        []byte
}

type ApprovalDecision struct {
	Approved bool
}

func init() {
	schema.Register[*EditPromptInfo]()
	schema.Register[*EditInterruptState]()
	schema.Register[*ApprovalDecision]()
}

type toolTelemetry struct {
	Bus       *control.EventBus
	Doom      *control.DoomLoopGuard
	Budget    *control.BudgetGuard
	Trace     *tx.TraceLogger
	mu        sync.Mutex
	sessionID string
	turnID    string
}

func (tt *toolTelemetry) SetActiveTurn(sessionID, turnID string) {
	if tt == nil {
		return
	}
	tt.mu.Lock()
	tt.sessionID = sessionID
	tt.turnID = turnID
	tt.mu.Unlock()
}

func (tt *toolTelemetry) activeTurn() (string, string) {
	if tt == nil {
		return "", ""
	}
	tt.mu.Lock()
	defer tt.mu.Unlock()
	return tt.sessionID, tt.turnID
}

// codedErr is a structured diagnostic: [CODE] message | hint: ...
func codedErr(code, msg, hint string) error {
	return fmt.Errorf("[%s] %s | hint: %s", code, msg, hint)
}

func budgetLimits(g *control.BudgetGuard) (maxSteps, maxTokens int) {
	if g == nil {
		return 24, 0
	}
	cfg := g.Config()
	return cfg.MaxToolSteps, cfg.MaxSessionTokens
}

// preCheck blocks tool execution before the body runs when budget is exhausted.
func (tt *toolTelemetry) preCheck(toolName string) error {
	if tt == nil || tt.Budget == nil {
		return nil
	}
	stats := tt.Budget.Stats()
	maxSteps, maxTokens := budgetLimits(tt.Budget)
	if maxSteps > 0 && stats.ToolSteps >= maxSteps {
		err := codedErr("BUDGET_EXCEEDED", fmt.Sprintf("tool step budget exhausted: %d/%d steps used", stats.ToolSteps, maxSteps), "finish with a summary instead of starting new tool calls")
		if tt.Bus != nil {
			tt.Bus.Publish(control.HarnessEvent{Kind: control.EventToolResult, ToolName: toolName, IsError: true, Error: err.Error()})
		}
		return err
	}
	if maxTokens > 0 && stats.SessionTokens >= maxTokens {
		err := codedErr("BUDGET_EXCEEDED", fmt.Sprintf("session token budget exhausted: %d/%d tokens used", stats.SessionTokens, maxTokens), "finish with a summary instead of starting new tool calls")
		if tt.Bus != nil {
			tt.Bus.Publish(control.HarnessEvent{Kind: control.EventToolResult, ToolName: toolName, IsError: true, Error: err.Error()})
		}
		return err
	}
	return nil
}

func (tt *toolTelemetry) record(toolName, argsJSON string, start time.Time, err error) error {
	return tt.recordSource(toolName, argsJSON, start, "", "", "", err)
}

func (tt *toolTelemetry) recordSource(toolName, argsJSON string, start time.Time, sourceID, sourceLabel, sourceURI string, err error) error {
	durMs := time.Since(start).Milliseconds()
	errCode := ""
	if err != nil {
		errCode = err.Error()
	}
	if tt != nil && tt.Bus != nil {
		sessionID, turnID := tt.activeTurn()
		tt.Bus.Publish(control.HarnessEvent{
			Kind:        control.EventToolResult,
			SessionID:   sessionID,
			TurnID:      turnID,
			ToolName:    toolName,
			SourceID:    sourceID,
			SourceLabel: sourceLabel,
			SourceURI:   sourceURI,
			IsError:     err != nil,
			Error:       errCode,
		})
	}
	if tt != nil && tt.Trace != nil {
		_ = tt.Trace.Record(tx.TraceEvent{
			Kind:       "tool",
			ToolName:   toolName,
			DurationMs: durMs,
			IsError:    err != nil,
			ErrorCode:  errCode,
		})
	}
	if tt != nil && tt.Budget != nil {
		warn, exceeded := tt.Budget.RecordStep(0)
		if warn && tt.Bus != nil {
			tt.Bus.Publish(control.HarnessEvent{Kind: control.EventBudgetWarning, ToolName: toolName})
		}
		if exceeded {
			return fmt.Errorf("tool step budget exceeded")
		}
	}
	if tt != nil && tt.Doom != nil {
		tripped, hint := tt.Doom.Record(toolName, argsJSON, errCode)
		if tripped {
			if tt.Bus != nil {
				tt.Bus.Publish(control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
			}
			return fmt.Errorf("doom loop circuit breaker: %s", hint)
		}
	}
	return err
}

// --- 1. read ---

type ReadTool struct {
	Router       *source.Router
	Doc          *tx.LiveDocument
	Docs         host.DocumentHost
	Workspace    host.WorkspaceHost
	Skills       *skills.Registry
	MCP          *mcp.Registry
	SpillMaxByte int
	Telemetry    *toolTelemetry
}

func (t *ReadTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "read",
		Desc: "Unified read over workspace state (cmd://, calendar://, pantry://, vivarium://, timer://, vault://index), vault://<relpath>, asterml://current/{raw|objects|graph|schedule|assess}, skill://, mcp://, source://, doi://, pmid://, pmc://, rrid://, pubchem://, https://",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri":     {Type: schema.String, Required: true, Desc: "URI: cmd://{list|describe/<id>}, calendar://{today|upcoming|date/YYYY-MM-DD|range|all}, pantry://{all|low|expiring|expired|matched|search?q=...}, vivarium://{all|cages|alerts}, timer://active, vault://index, vault://<relpath>, asterml://current/{raw|objects|graph|schedule|assess}, skill://, mcp://, source://, doi://, pmid://, pmc://, rrid://, pubchem://, https://"},
			"section": {Type: schema.String, Desc: "Section heading to read within the resource"},
			"offset":  {Type: schema.Integer, Desc: "Line/record offset"},
			"limit":   {Type: schema.Integer, Desc: "Maximum lines/records to return"},
			"query":   {Type: schema.String, Desc: "Text query filter"},
		}),
	}, nil
}

func (t *ReadTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("read"); err != nil {
		return "", err
	}
	start := time.Now()
	var req struct {
		URI     string `json:"uri"`
		Section string `json:"section"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
		Query   string `json:"query"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend read args as a JSON object with uri"))
	}
	if req.URI == "" {
		return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_ARGS", "uri is required", `set uri, e.g. "vault://exp.asterml"`))
	}

	if strings.HasPrefix(req.URI, "cmd://") ||
		strings.HasPrefix(req.URI, "calendar://") ||
		strings.HasPrefix(req.URI, "pantry://") ||
		strings.HasPrefix(req.URI, "vivarium://") ||
		strings.HasPrefix(req.URI, "timer://") ||
		req.URI == "vault://index" ||
		strings.HasPrefix(req.URI, "vault://index?") {
		var out string
		var err error
		if t.Workspace != nil {
			out, err = t.Workspace.ReadWorkspace(req.URI, req.Query, req.Offset, req.Limit)
		} else if strings.HasPrefix(req.URI, "cmd://") {
			out, err = astercorehost.ReadBuiltinWorkspace("", req.URI, req.Query, req.Offset, req.Limit)
		} else {
			err = codedErr("WORKSPACE_UNAVAILABLE", "workspace host is not attached", "attach host.WorkspaceHost to read calendar/pantry/vivarium/timer/vault://index")
		}
		if err != nil {
			return "", t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.SpillMaxByte > 0 && len(out) > t.SpillMaxByte {
			reduced, _, rerr := compaction.ReduceToolResult("read", out, t.SpillMaxByte, func(body string) (string, error) {
				return req.URI, nil
			})
			if rerr == nil {
				out = reduced
			}
		}
		return out, t.Telemetry.record("read", argsJSON, start, nil)
	}

	if strings.HasPrefix(req.URI, "asterml://") {
		if strings.HasSuffix(req.URI, ".asterml") {
			req.URI = "asterml://current/raw"
		}
		if t.Docs != nil {
			out, err := t.Docs.Inspect(req.URI)
			return out, t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.Doc == nil {
			return "", t.Telemetry.record("read", argsJSON, start, fmt.Errorf("no active LiveDocument"))
		}
		out, err := asterml.ReadURI(t.Doc.Buffer, req.URI)
		return out, t.Telemetry.record("read", argsJSON, start, err)
	}
	if strings.HasPrefix(req.URI, "skill://") {
		if t.Skills == nil {
			return "", t.Telemetry.record("read", argsJSON, start, fmt.Errorf("no active skills registry"))
		}
		out, err := t.Skills.ReadURI(req.URI)
		return out, t.Telemetry.record("read", argsJSON, start, err)
	}
	if strings.HasPrefix(req.URI, "mcp://") {
		if t.MCP == nil {
			return "", t.Telemetry.record("read", argsJSON, start, fmt.Errorf("no active MCP registry"))
		}
		out, err := t.MCP.ReadURI(ctx, req.URI)
		if err != nil {
			return "", t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.SpillMaxByte > 0 && len(out) > t.SpillMaxByte {
			reduced, _, rerr := compaction.ReduceToolResult("read", out, t.SpillMaxByte, func(body string) (string, error) {
				return req.URI, nil
			})
			if rerr == nil {
				out = reduced
			}
		}
		return out, t.Telemetry.record("read", argsJSON, start, nil)
	}

	rec, err := t.Router.Read(ctx, req.URI, source.ReadOptions{
		Section: req.Section,
		Offset:  req.Offset,
		Limit:   req.Limit,
		Query:   req.Query,
	})
	if err != nil {
		return "", t.Telemetry.record("read", argsJSON, start, err)
	}
	out, err := json.Marshal(rec)
	return string(out), t.Telemetry.recordSource("read", argsJSON, start, rec.SourceID, rec.Title, rec.URI, err)
}

// --- 2. calc ---

type CalcTool struct {
	Compute   host.ComputeHost
	Telemetry *toolTelemetry
}

func (t *CalcTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "calc",
		Desc: "Deterministic Quantity-Aware scientific expression evaluator",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"expr": {Type: schema.String, Desc: "Scientific expression, e.g. \"4 * 3 * 100 uL\""},
			"steps": {Type: schema.Array, Desc: "Optional sequential calculations: [{id,expr,display_unit}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
				"id": {Type: schema.String, Required: true}, "expr": {Type: schema.String, Required: true}, "display_unit": {Type: schema.String},
			}}},
			"display_unit": {Type: schema.String, Desc: "Optional unit to format the result in, e.g. mL"},
			"vars": {
				Type: schema.Object,
				Desc: "Variables available in expr: each value is an object {value: number, unit: string}, e.g. {\"vol\": {\"value\": 100, \"unit\": \"uL\"}}",
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"value": {Type: schema.Number, Required: true, Desc: "Numeric value"},
						"unit":  {Type: schema.String, Desc: "Unit of value, e.g. uL, mg/mL"},
					},
				},
			},
		}),
	}, nil
}

func (t *CalcTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("calc"); err != nil {
		return "", err
	}
	start := time.Now()
	var req struct {
		Expr        string `json:"expr"`
		DisplayUnit string `json:"display_unit"`
		Steps       []struct {
			ID          string `json:"id"`
			Expr        string `json:"expr"`
			DisplayUnit string `json:"display_unit"`
		} `json:"steps"`
		Vars map[string]struct {
			Value float64 `json:"value"`
			Unit  string  `json:"unit"`
		} `json:"vars"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", t.Telemetry.record("calc", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `resend calc args as {"expr":"..."}`))
	}
	if len(req.Steps) > 0 {
		if err := validateCalcSteps(req.Steps); err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, err)
		}
		vars := make(map[string]host.QuantityInput, len(req.Vars)+len(req.Steps))
		for k, v := range req.Vars {
			vars[k] = host.QuantityInput{Value: v.Value, Unit: v.Unit}
		}
		results := make([]map[string]any, 0, len(req.Steps))
		var final map[string]any
		for _, step := range req.Steps {
			var formatted, dim string
			var base float64
			if t.Compute != nil {
				res, err := t.Compute.Eval(step.Expr, vars, step.DisplayUnit)
				if err != nil {
					return "", t.Telemetry.record("calc", argsJSON, start, err)
				}
				formatted, base, dim = res.Formatted, res.Base, res.Dim
			} else {
				qvars := make(map[string]scimath.Quantity, len(vars))
				for k, v := range vars {
					q, err := scimath.NewQuantity(v.Value, v.Unit)
					if err != nil {
						return "", t.Telemetry.record("calc", argsJSON, start, fmt.Errorf("var %s: %w", k, err))
					}
					qvars[k] = q
				}
				q, err := scimath.Eval(step.Expr, qvars)
				if err != nil {
					return "", t.Telemetry.record("calc", argsJSON, start, err)
				}
				formatted, base, dim = fmt.Sprintf("%g (%s)", q.Base, q.Dim.String()), q.Base, q.Dim.String()
				if step.DisplayUnit != "" {
					formatted, err = q.Format(step.DisplayUnit)
					if err != nil {
						return "", t.Telemetry.record("calc", argsJSON, start, err)
					}
				}
			}
			unit, err := calcBaseUnit(dim)
			if err != nil {
				return "", t.Telemetry.record("calc", argsJSON, start, err)
			}
			vars[step.ID] = host.QuantityInput{Value: base, Unit: unit}
			final = map[string]any{"id": step.ID, "formatted": formatted, "base": base, "dim": dim}
			results = append(results, final)
		}
		b, _ := json.Marshal(map[string]any{"steps": results, "final": final})
		return string(b), t.Telemetry.record("calc", argsJSON, start, nil)
	}
	if req.Expr == "" {
		return "", t.Telemetry.record("calc", argsJSON, start, codedErr("INVALID_ARGS", "expr is required", `set expr, e.g. "4 * 100 uL"`))
	}
	if t.Compute != nil {
		hvars := make(map[string]host.QuantityInput, len(req.Vars))
		for k, v := range req.Vars {
			hvars[k] = host.QuantityInput{Value: v.Value, Unit: v.Unit}
		}
		res, err := t.Compute.Eval(req.Expr, hvars, req.DisplayUnit)
		if err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, err)
		}
		b, _ := json.Marshal(map[string]any{"formatted": res.Formatted, "base": res.Base, "dim": res.Dim})
		return string(b), t.Telemetry.record("calc", argsJSON, start, nil)
	}
	vars := make(map[string]scimath.Quantity, len(req.Vars))
	for k, v := range req.Vars {
		q, err := scimath.NewQuantity(v.Value, v.Unit)
		if err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, fmt.Errorf("var %s: %w", k, err))
		}
		vars[k] = q
	}
	q, err := scimath.Eval(req.Expr, vars)
	if err != nil {
		return "", t.Telemetry.record("calc", argsJSON, start, err)
	}
	formatted := fmt.Sprintf("%g (%s)", q.Base, q.Dim.String())
	if req.DisplayUnit != "" {
		f, err := q.Format(req.DisplayUnit)
		if err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, err)
		}
		formatted = f
	}
	b, _ := json.Marshal(map[string]any{"formatted": formatted, "base": q.Base, "dim": q.Dim.String()})
	return string(b), t.Telemetry.record("calc", argsJSON, start, nil)
}

func validateCalcSteps(steps []struct {
	ID          string `json:"id"`
	Expr        string `json:"expr"`
	DisplayUnit string `json:"display_unit"`
}) error {
	seen := make(map[string]bool, len(steps))
	for _, step := range steps {
		if step.ID == "" || step.Expr == "" || seen[step.ID] {
			return codedErr("INVALID_ARGS", "each calc step requires a unique id and expr", "provide non-empty, unique step ids and expressions")
		}
		seen[step.ID] = true
	}
	return nil
}

func calcBaseUnit(dim string) (string, error) {
	switch dim {
	case "Dimensionless":
		return "1", nil
	case "Mass":
		return "g", nil
	case "Volume":
		return "L", nil
	case "Time":
		return "s", nil
	case "Amount":
		return "mol", nil
	case "MassConcentration":
		return "g/L", nil
	case "Molarity":
		return "M", nil
	default:
		return "", fmt.Errorf("cannot chain calc result with unsupported dimension %q", dim)
	}
}

// --- 3. viz ---

type VizTool struct {
	mu        sync.Mutex
	Viz       host.VizHost
	scenes    map[string]*scimath.RuntimeScene
	Telemetry *toolTelemetry
}

func NewVizTool(tt *toolTelemetry) *VizTool {
	return &VizTool{
		Viz:       standalone.NewHost(nil, nil).Viz,
		scenes:    make(map[string]*scimath.RuntimeScene),
		Telemetry: tt,
	}
}

func (t *VizTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "viz",
		Desc: "AsterViz v2 declarative scientific canvas (compose, patch, compile_to)",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"action":    {Type: schema.String, Required: true, Enum: []string{"catalog", "schema", "compose", "patch", "compile_to"}, Desc: "catalog=list components, schema=describe spec format, compose=create scene from spec, patch=set an input value, compile_to=project scene to asterml"},
			"scene_id":  {Type: schema.String, Desc: "Scene identifier (required for compose/patch/compile_to)"},
			"component": {Type: schema.String, Desc: "Component name for catalog/schema queries, e.g. calculator"},
			"spec": {
				Type: schema.Object,
				Desc: "AsterCore asterviz.InteractiveSceneSpec for compose: {id,title,groups,inputs,derived,constraints,nodes,transfers,annotations}. inputs:[]object{id,label,value:number,unit,min:number,max:number,step:number}; derived:[]object{id,label,expr,unit}; constraints:[]object{id,label,expr,severity} (dimensional comparisons like `prep_vol <= 5 mL` must include units on both sides); nodes:[]object{id,kind(vessel|pipette|readout|chart),role(primary|secondary|supporting|context),label,bind,fill_frac}; transfers/annotations as in viz schema action.",
				SubParams: map[string]*schema.ParameterInfo{
					"id":     {Type: schema.String, Desc: "Scene spec id"},
					"title":  {Type: schema.String, Desc: "Scene title"},
					"size":   {Type: schema.String, Enum: []string{"inline", "small", "medium", "large"}, Desc: "Widget size class: inline | small | medium | large"},
					"groups": {Type: schema.Array, Desc: "Group names", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
					"inputs": {Type: schema.Array, Desc: "Numeric inputs: [{id,label,value:number,unit,min:number,max:number,step:number}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "label": {Type: schema.String}, "value": {Type: schema.Number, Desc: "Initial numeric value"}, "unit": {Type: schema.String, Desc: "Unit e.g. uL, mL (empty for dimensionless counts)"}, "min": {Type: schema.Number}, "max": {Type: schema.Number}, "step": {Type: schema.Number},
					}}},
					"state": {Type: schema.Array, Desc: "Typed reactive state: [{id,label,type(number|quantity|bool|enum|selection|collection),value,unit,min,max,step,options,items,ephemeral}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "label": {Type: schema.String}, "type": {Type: schema.String, Enum: []string{"number", "quantity", "bool", "enum", "selection", "collection"}}, "unit": {Type: schema.String}, "min": {Type: schema.Number}, "max": {Type: schema.Number}, "step": {Type: schema.Number}, "ephemeral": {Type: schema.Boolean},
					}}},
					"derived": {Type: schema.Array, Desc: "Derived values: [{id,label,kind(''|'seq'),expr,prefix,count,unit}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "label": {Type: schema.String}, "kind": {Type: schema.String, Desc: "Optional 'seq' to generate S01..Snn list"}, "expr": {Type: schema.String, Desc: "Quantity-aware or ternary (cond ? a : b) expr"}, "prefix": {Type: schema.String}, "count": {Type: schema.String}, "unit": {Type: schema.String, Desc: "Display unit, e.g. mL"},
					}}},
					"root": {Type: schema.String, Desc: "Optional root component id for flat adjacency-list layout"},
					"components": {Type: schema.Array, Desc: "Flat layout/control components: [{id,type(row|column|grid|wrap|repeat|number_input|segmented|checkbox|chip_select|readout|vessel|pipette|slide|plate_grid|badge),relation,role,columns,label,children,from,as,template,bindings,on_click}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "type": {Type: schema.String}, "relation": {Type: schema.String}, "role": {Type: schema.String}, "columns": {Type: schema.Integer}, "label": {Type: schema.String},
					}}},
					"constraints": {Type: schema.Array, Desc: "Constraints: [{id,label,expr,severity}] — dimensional comparisons (e.g. prep_vol <= 5 mL) must include units on both sides", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "label": {Type: schema.String}, "expr": {Type: schema.String, Desc: "Boolean expr; include units on both sides if dimensional, e.g. prep_vol <= 5 mL"}, "severity": {Type: schema.String, Desc: "warning|error"},
					}}},
					"nodes": {Type: schema.Array, Desc: "Nodes: [{id,kind(vessel|pipette|readout|chart),role(primary|secondary|supporting|context),label,bind,fill_frac}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "kind": {Type: schema.String, Enum: []string{"vessel", "pipette", "readout", "chart"}}, "role": {Type: schema.String, Enum: []string{"primary", "secondary", "supporting", "context"}}, "label": {Type: schema.String}, "bind": {Type: schema.String, Desc: "Input/derived id to bind value_label to"}, "fill_frac": {Type: schema.Number},
					}}},
					"transfers": {Type: schema.Array, Desc: "Transfers: [{id,from_node,from_anchor,to_node,to_anchor,label,unit,progress}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "from_node": {Type: schema.String}, "from_anchor": {Type: schema.String}, "to_node": {Type: schema.String}, "to_anchor": {Type: schema.String}, "label": {Type: schema.String}, "unit": {Type: schema.String}, "progress": {Type: schema.Number},
					}}},
					"annotations": {Type: schema.Array, Desc: "Annotations: [{id,target_node,anchor,text,priority}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
						"id": {Type: schema.String}, "target_node": {Type: schema.String}, "anchor": {Type: schema.String}, "text": {Type: schema.String}, "priority": {Type: schema.Integer},
					}}},
				},
			},
			"input_id": {Type: schema.String, Desc: "Input or state id to patch (patch action)"},
			"state_id": {Type: schema.String, Desc: "Alias for input_id when patching typed state"},
			"value":    {Type: schema.String, Desc: "New value for input_id/state_id (JSON number, boolean, or string)"},
		}),
	}, nil
}

var vizComponents = []map[string]any{
	{"name": "calculator", "description": "Inputs + derived quantities evaluated deterministically (0 LLM calls)"},
	{"name": "group_table", "description": "Group/replicates table projected from groups + replicates input"},
	{"name": "plate", "description": "96-well plate assignments derived from groups x replicates"},
}

func vizSpecSchema() map[string]any {
	return map[string]any{
		"id":          "string: scene spec id",
		"title":       "string: scene title",
		"groups":      "string[]: group names",
		"inputs":      "[]object{id,label,value:number,unit,min:number,max:number,step:number}",
		"derived":     "[]object{id,label,expr,unit}",
		"constraints": "[]object{id,label,expr,severity} — dimensional comparisons like `prep_vol ⩽ 5 mL` must include units on both sides",
		"nodes":       "[]object{id,kind(vessel|pipette|readout|chart),role(primary|secondary|supporting|context),label,bind,fill_frac}",
		"transfers":   "[]object{id,from_node,from_anchor,to_node,to_anchor,label,unit,progress}",
		"annotations": "[]object{id,target_node,anchor,text,priority}",
	}
}

func (t *VizTool) publishScene(sceneID, out string) {
	if t.Telemetry != nil && t.Telemetry.Bus != nil && out != "" {
		sid, tid := t.Telemetry.activeTurn()
		var meta struct {
			Revision uint64 `json:"revision"`
		}
		_ = json.Unmarshal([]byte(out), &meta)
		t.Telemetry.Bus.Publish(control.HarnessEvent{
			Kind:          control.EventSceneUpdated,
			SessionID:     sid,
			TurnID:        tid,
			ToolName:      "viz",
			SceneID:       sceneID,
			SceneRevision: meta.Revision,
			SceneJSON:     out,
		})
	}
}

func (t *VizTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("viz"); err != nil {
		return "", err
	}
	start := time.Now()
	var req struct {
		Action    string             `json:"action"`
		SceneID   string             `json:"scene_id"`
		Component string             `json:"component"`
		Spec      *scimath.SceneSpec `json:"spec"`
		InputID   string             `json:"input_id"`
		StateID   string             `json:"state_id"`
		Value     any                `json:"value"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `resend viz args as {"action":"catalog"}`))
	}
	if req.Action == "" {
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "action is required", "use viz catalog to list actions and components"))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.scenes == nil {
		t.scenes = make(map[string]*scimath.RuntimeScene)
	}

	if t.Viz != nil {
		switch req.Action {
		case "catalog":
			raw, err := t.Viz.Catalog()
			if err != nil {
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			if req.Component != "" {
				var items []map[string]any
				_ = json.Unmarshal([]byte(raw), &items)
				for _, it := range items {
					if name, _ := it["name"].(string); strings.EqualFold(name, req.Component) {
						b, _ := json.Marshal(map[string]any{"actions": []string{"catalog", "schema", "compose", "patch", "compile_to"}, "component": req.Component, "component_info": it})
						return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
					}
				}
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_COMPONENT", fmt.Sprintf("unknown component %q", req.Component), "call viz catalog without component for the full list"))
			}
			var items any
			_ = json.Unmarshal([]byte(raw), &items)
			b, _ := json.Marshal(map[string]any{"actions": []string{"catalog", "schema", "compose", "patch", "compile_to"}, "components": items})
			return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
		case "schema":
			if req.Component != "" {
				raw, err := t.Viz.Schema(req.Component)
				if err != nil {
					return "", t.Telemetry.record("viz", argsJSON, start, err)
				}
				return raw, t.Telemetry.record("viz", argsJSON, start, nil)
			}
			b, _ := json.Marshal(map[string]any{"action": "schema", "spec": vizSpecSchema()})
			return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
		case "compose":
			if req.SceneID == "" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "scene_id is required for compose", "set scene_id and spec, or call viz schema for the spec format"))
			}
			var rawArgs map[string]json.RawMessage
			_ = json.Unmarshal([]byte(argsJSON), &rawArgs)
			specJSON := rawArgs["spec"]
			if len(specJSON) == 0 || string(specJSON) == "null" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "compose requires spec", "call viz schema for the spec format"))
			}
			var probe struct {
				Inputs     []any `json:"inputs"`
				State      []any `json:"state"`
				Derived    []any `json:"derived"`
				Nodes      []any `json:"nodes"`
				Components []any `json:"components"`
			}
			if json.Unmarshal(specJSON, &probe) == nil && len(probe.Inputs) == 0 && len(probe.State) == 0 && len(probe.Derived) == 0 && len(probe.Nodes) == 0 && len(probe.Components) == 0 {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("compose spec must declare at least one of inputs, state, derived, nodes, or components (got args=%s)", argsJSON), "provide non-empty inputs/state/derived/nodes/components inside spec"))
			}
			out, err := t.Viz.Compose(req.SceneID, specJSON)
			if err == nil {
				t.publishScene(req.SceneID, out)
			}
			return out, t.Telemetry.record("viz", argsJSON, start, err)
		case "patch":
			targetID := req.InputID
			if targetID == "" {
				targetID = req.StateID
			}
			if targetID == "" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "input_id or state_id is required for patch", "set input_id/state_id and value"))
			}
			var out string
			var err error
			if sv, ok := t.Viz.(host.StateVizHost); ok {
				out, err = sv.PatchState(req.SceneID, targetID, req.Value)
			} else if f, ok := req.Value.(float64); ok {
				out, err = t.Viz.Patch(req.SceneID, targetID, f)
			} else {
				err = codedErr("INVALID_ARGS", "value must be numeric on this host", "provide numeric value or astercore host")
			}
			if err != nil && strings.Contains(err.Error(), "unknown scene_id") {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", err.Error(), "compose the scene first with action compose"))
			}
			if err == nil {
				t.publishScene(req.SceneID, out)
			}
			return out, t.Telemetry.record("viz", argsJSON, start, err)
		case "compile_to":
			aml, err := t.Viz.CompileToAsterML(req.SceneID)
			if err != nil {
				if strings.Contains(err.Error(), "unknown scene_id") {
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", err.Error(), "compose the scene first with action compose"))
				}
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "asterml": aml})
			return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
		default:
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported viz action %q", req.Action), "use one of catalog, schema, compose, patch, compile_to"))
		}
	}

	switch req.Action {
	case "catalog":
		out := map[string]any{
			"actions":    []string{"catalog", "schema", "compose", "patch", "compile_to"},
			"components": vizComponents,
		}
		if req.Component != "" {
			out["component"] = req.Component
			found := false
			for _, c := range vizComponents {
				if c["name"] == req.Component {
					out["component_info"] = c
					found = true
				}
			}
			if !found {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_COMPONENT", fmt.Sprintf("unknown component %q", req.Component), "call viz catalog without component for the full list"))
			}
		}
		b, _ := json.Marshal(out)
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "schema":
		out := map[string]any{"action": "schema", "spec": vizSpecSchema()}
		if req.Component != "" {
			out["component"] = req.Component
		}
		if req.SceneID != "" {
			if rs, ok := t.scenes[req.SceneID]; ok {
				out["scene_id"] = req.SceneID
				out["current_spec"] = rs.Spec
			} else {
				out["scene_id"] = req.SceneID
				out["known"] = false
			}
		}
		b, _ := json.Marshal(out)
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "compose":
		if req.SceneID == "" {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "scene_id is required for compose", "set scene_id and spec, or call viz schema for the spec format"))
		}
		if req.Spec == nil {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "compose requires spec", "call viz schema for the spec format"))
		}
		rs, err := scimath.NewRuntimeScene(*req.Spec)
		if err != nil {
			return "", t.Telemetry.record("viz", argsJSON, start, err)
		}
		t.scenes[req.SceneID] = rs
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "formatted": rs.LastEval.Formatted, "violations": rs.LastEval.Violations, "wells": len(rs.LastEval.Wells)})
		t.publishScene(req.SceneID, string(b))
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "patch":
		targetID := req.InputID
		if targetID == "" {
			targetID = req.StateID
		}
		if targetID == "" {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "input_id is required for patch", "set input_id and value"))
		}
		rs, ok := t.scenes[req.SceneID]
		if !ok {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", fmt.Sprintf("unknown scene_id %q", req.SceneID), "compose the scene first with action compose"))
		}
		fval, ok := req.Value.(float64)
		if !ok {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "value must be numeric on standalone runtime scene", "pass numeric value"))
		}
		if err := rs.Patch(targetID, fval); err != nil {
			return "", t.Telemetry.record("viz", argsJSON, start, err)
		}
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "formatted": rs.LastEval.Formatted, "violations": rs.LastEval.Violations, "wells": len(rs.LastEval.Wells)})
		t.publishScene(req.SceneID, string(b))
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "compile_to":
		rs, ok := t.scenes[req.SceneID]
		if !ok {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", fmt.Sprintf("unknown scene_id %q", req.SceneID), "compose the scene first with action compose"))
		}
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "asterml": rs.CompileToAsterML()})
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	default:
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported viz action %q", req.Action), "use one of catalog, schema, compose, patch, compile_to"))
	}
}

// --- 4. edit (wrapped by Harness Gate) ---

type EditTool struct {
	Doc       *tx.LiveDocument
	Docs      host.DocumentHost
	Gate      *tx.HarnessGate
	Telemetry *toolTelemetry
}

func (t *EditTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "edit",
		Desc: "Atomic hybrid & semantic document edit (in-process astercmd command_id batches, line:hash anchors, or target_block_id patches) governed by Harness Gate + Intent WAL",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri":             {Type: schema.String, Required: true, Desc: "Target document URI"},
			"expected_hash":   {Type: schema.String, Required: true, Desc: "SHA-256 of current on-disk content the edit is based on"},
			"idempotency_key": {Type: schema.String, Required: true, Desc: "Idempotency key unique per edit intent"},
			"ops": {
				Type:     schema.Array,
				Required: true,
				Desc:     "Edit operations: either semantic astercmd {command_id, args, client_ref} (inspect commands via read('cmd://list') / read('cmd://describe/<id>')) OR surgical {anchor, replacement} / {target_block_id, field, value}",
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"command_id":      {Type: schema.String, Desc: "In-process astercmd command ID (e.g. group.create, plate.create, plate.assign_wells, step.create, block.insert, block.update, lab.check)"},
						"args":            {Type: schema.Object, Desc: "Arguments object for command_id (schema from read('cmd://describe/<id>'))"},
						"client_ref":      {Type: schema.String, Desc: "Optional intra-batch reference ID so later ops (e.g. plate.assign_wells) can reference an ID created earlier in the same batch"},
						"anchor":          {Type: schema.String, Desc: "Line anchor 'line:hash' for raw replacement"},
						"replacement":     {Type: schema.String, Desc: "Replacement text for anchor"},
						"target_block_id": {Type: schema.String, Desc: "Target fenced block id"},
						"field":           {Type: schema.String, Desc: "Field within the target block"},
						"value":           {Type: schema.String, Desc: "New field value"},
					},
				},
			},
		}),
	}, nil
}

// editOpJSON accepts both snake_case keys (as declared in Info) and the
// capitalized keys of tx.EditOp (existing callers/tests).
type editOpJSON struct {
	Anchor        string         `json:"anchor"`
	Replacement   string         `json:"replacement"`
	TargetBlockID string         `json:"target_block_id"`
	Field         string         `json:"field"`
	Value         string         `json:"value"`
	CommandID     string         `json:"command_id"`
	Args          map[string]any `json:"args"`
	ClientRef     string         `json:"client_ref"`
	AnchorAlt     string         `json:"Anchor"`
	ReplAlt       string         `json:"Replacement"`
	TargetAlt     string         `json:"TargetBlockID"`
	FieldAlt      string         `json:"Field"`
	ValueAlt      string         `json:"Value"`
	CommandAlt    string         `json:"CommandID"`
	ArgsAlt       map[string]any `json:"Args"`
	ClientRefAlt  string         `json:"ClientRef"`
}

func (o editOpJSON) toEditOp() tx.EditOp {
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	args := o.Args
	if args == nil {
		args = o.ArgsAlt
	}
	return tx.EditOp{
		Anchor:        pick(o.Anchor, o.AnchorAlt),
		Replacement:   pick(o.Replacement, o.ReplAlt),
		TargetBlockID: pick(o.TargetBlockID, o.TargetAlt),
		Field:         pick(o.Field, o.FieldAlt),
		Value:         pick(o.Value, o.ValueAlt),
		CommandID:     pick(o.CommandID, o.CommandAlt),
		Args:          args,
		ClientRef:     pick(o.ClientRef, o.ClientRefAlt),
	}
}

func (t *EditTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("edit"); err != nil {
		return "", err
	}
	start := time.Now()
	wasInterrupted, hasState, st := tool.GetInterruptState[*EditInterruptState](ctx)
	if !wasInterrupted {
		var req struct {
			URI            string       `json:"uri"`
			ExpectedHash   string       `json:"expected_hash"`
			IdempotencyKey string       `json:"idempotency_key"`
			Ops            []editOpJSON `json:"ops"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend edit args as a JSON object with uri, expected_hash, idempotency_key, ops"))
		}
		if req.URI == "" || req.ExpectedHash == "" || req.IdempotencyKey == "" || len(req.Ops) == 0 {
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "uri, expected_hash, idempotency_key and non-empty ops are required", "declare all required fields; see edit tool schema"))
		}
		ops := make([]tx.EditOp, len(req.Ops))
		for i, o := range req.Ops {
			ops[i] = o.toEditOp()
		}
		if t.Docs != nil {
			if t.Docs.Dirty() {
				return "", t.Telemetry.record("edit", argsJSON, start, tx.ErrUnsavedDraft)
			}
			if _, err := t.Docs.RefreshContext(); err != nil {
				return "", t.Telemetry.record("edit", argsJSON, start, err)
			}
			if tx.NormalizeHash(t.Docs.DiskHash()) != tx.NormalizeHash(req.ExpectedHash) {
				return "", t.Telemetry.record("edit", argsJSON, start, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read the document and retry with its current hash", tx.ErrConflict, safeShort(t.Docs.DiskHash()), safeShort(req.ExpectedHash)))
			}
			diff, err := t.Docs.PreviewEdit(req.ExpectedHash, ops)
			if err != nil {
				if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
					return "", t.Telemetry.record("edit", argsJSON, start, err)
				}
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("EDIT_FAILED", err.Error(), "check command_id/args or anchor/target_block_id values, then re-read the document"))
			}
			opsJSON, _ := json.Marshal(ops)
			return "", tool.StatefulInterrupt(ctx,
				&EditPromptInfo{URI: req.URI, ExpectedHash: req.ExpectedHash, DiffPreview: diff},
				&EditInterruptState{URI: req.URI, ExpectedHash: req.ExpectedHash, IdempotencyKey: req.IdempotencyKey, OpsJSON: opsJSON},
			)
		}
		if t.Doc == nil || t.Gate == nil {
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("EDIT_UNAVAILABLE", "no active document/gate", "open a session with a document before editing"))
		}
		if t.Gate.ModeLab && t.Gate.ApplyFn == nil {
			return "", t.Telemetry.record("edit", argsJSON, start, tx.ErrModeLabShield)
		}
		if t.Doc.Dirty {
			return "", t.Telemetry.record("edit", argsJSON, start, tx.ErrUnsavedDraft)
		}
		if _, err := t.Doc.RefreshContext(); err != nil {
			return "", t.Telemetry.record("edit", argsJSON, start, err)
		}
		if tx.NormalizeHash(t.Doc.DiskHash) != tx.NormalizeHash(req.ExpectedHash) {
			return "", t.Telemetry.record("edit", argsJSON, start, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read the document and retry with its current hash", tx.ErrConflict, safeShort(t.Doc.DiskHash), safeShort(req.ExpectedHash)))
		}
		var nextSrc string
		var err error
		if t.Gate.ApplyFn != nil {
			nextSrc, err = t.Gate.ApplyFn(t.Doc.Buffer, ops, t.Gate.ModeLab)
		} else {
			nextSrc, err = tx.ApplyHybridEdit(t.Doc.Buffer, ops)
		}
		if err != nil {
			if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
				return "", t.Telemetry.record("edit", argsJSON, start, err)
			}
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("EDIT_FAILED", err.Error(), "check command_id/args or anchor/target_block_id values, then re-read the document"))
		}
		diff := tx.UnifiedDiff(t.Doc.Buffer, nextSrc, t.Doc.Path)
		opsJSON, _ := json.Marshal(ops)
		return "", tool.StatefulInterrupt(ctx,
			&EditPromptInfo{URI: req.URI, ExpectedHash: req.ExpectedHash, DiffPreview: diff},
			&EditInterruptState{URI: req.URI, ExpectedHash: req.ExpectedHash, IdempotencyKey: req.IdempotencyKey, OpsJSON: opsJSON},
		)
	}
	if !hasState {
		return "", fmt.Errorf("missing edit interrupt state")
	}
	ops := st.Ops
	if len(ops) == 0 && len(st.OpsJSON) > 0 {
		if err := json.Unmarshal(st.OpsJSON, &ops); err != nil {
			return "", fmt.Errorf("decode edit interrupt ops: %w", err)
		}
	}
	isResume, hasData, ans := tool.GetResumeContext[*ApprovalDecision](ctx)
	if !isResume || !hasData || !ans.Approved {
		return "edit_declined_by_user", t.Telemetry.record("edit", argsJSON, start, nil)
	}
	if t.Docs != nil {
		res, err := t.Docs.CommitEdit(st.ExpectedHash, st.IdempotencyKey, ops)
		if err != nil {
			return "", t.Telemetry.record("edit", argsJSON, start, err)
		}
		out, _ := json.Marshal(res)
		return string(out), t.Telemetry.record("edit", argsJSON, start, nil)
	}
	prevApprove := t.Gate.ApproveFn
	t.Gate.ApproveFn = func(string) bool { return true }
	res, err := t.Gate.ExecuteEdit(t.Doc, st.ExpectedHash, st.IdempotencyKey, ops)
	t.Gate.ApproveFn = prevApprove
	if err != nil {
		return "", t.Telemetry.record("edit", argsJSON, start, err)
	}
	out, _ := json.Marshal(res)
	return string(out), t.Telemetry.record("edit", argsJSON, start, nil)
}

func safeShort(s string) string {
	if len(s) <= 8 {
		return s
	}
	return strings.TrimSpace(s[:8])
}
