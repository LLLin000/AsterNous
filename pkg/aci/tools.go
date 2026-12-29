package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

var aciCallSeq atomic.Int64

// TelemetryHooks connects ACI tools to Harness EventBus, DoomLoop, Budget,
// TraceLogger, and DraftWidget notifications without importing runtime.
type TelemetryHooks struct {
	Bus        *control.EventBus
	Doom       *control.DoomLoopGuard
	Budget     *control.BudgetGuard
	Trace      *tx.TraceLogger
	ActiveTurn func() (sessionID, turnID string)
}

func (th *TelemetryHooks) preCheck(toolName string) error {
	if th == nil || th.Budget == nil {
		return nil
	}
	stats := th.Budget.Stats()
	cfg := th.Budget.Config()
	maxSteps := cfg.MaxToolSteps
	if maxSteps <= 0 {
		maxSteps = 24
	}
	if stats.ToolSteps >= maxSteps {
		err := fmt.Errorf("[BUDGET_EXCEEDED] tool step budget exhausted: %d/%d steps used | hint: finish with a summary", stats.ToolSteps, maxSteps)
		th.publishTool(toolName, "", 0, "", err.Error(), true, false, nil)
		return err
	}
	if cfg.MaxSessionTokens > 0 && stats.SessionTokens >= cfg.MaxSessionTokens {
		err := fmt.Errorf("[BUDGET_EXCEEDED] session token budget exhausted: %d/%d | hint: finish with a summary", stats.SessionTokens, cfg.MaxSessionTokens)
		th.publishTool(toolName, "", 0, "", err.Error(), true, false, nil)
		return err
	}
	return nil
}

func (th *TelemetryHooks) publishTool(toolName, argsJSON string, durMs int64, outStr, errStr string, isErr, txCommitted bool, txAffectedIDs []string) {
	if th == nil || th.Bus == nil {
		return
	}
	var sid, tid string
	if th.ActiveTurn != nil {
		sid, tid = th.ActiveTurn()
	}
	if len(outStr) > 8192 {
		outStr = outStr[:8192] + "..."
	}
	if len(argsJSON) > 4096 {
		argsJSON = argsJSON[:4096] + "..."
	}
	callID := fmt.Sprintf("aci-%d", aciCallSeq.Add(1))
	th.Bus.Publish(control.HarnessEvent{
		Kind:          control.EventToolResult,
		SessionID:     sid,
		TurnID:        tid,
		ToolName:      toolName,
		CallID:        callID,
		ToolArgsJSON:  argsJSON,
		DurationMs:    durMs,
		TxCommitted:   txCommitted,
		TxAffectedIDs: append([]string(nil), txAffectedIDs...),
		IsError:       isErr,
		Error:         errStr,
		ToolOutput:    outStr,
	})
}

func (th *TelemetryHooks) record(toolName, argsJSON string, start time.Time, outStr string, err error) error {
	return th.recordTx(toolName, argsJSON, start, outStr, false, nil, err)
}

func (th *TelemetryHooks) recordTx(toolName, argsJSON string, start time.Time, outStr string, txCommitted bool, txAffectedIDs []string, err error) error {
	durMs := time.Since(start).Milliseconds()
	errCode := ""
	if err != nil {
		errCode = err.Error()
	}
	th.publishTool(toolName, argsJSON, durMs, outStr, errCode, err != nil, txCommitted, txAffectedIDs)
	if th != nil && th.Trace != nil {
		_ = th.Trace.Record(tx.TraceEvent{
			Kind:       "tool",
			ToolName:   toolName,
			DurationMs: durMs,
			IsError:    err != nil,
			ErrorCode:  errCode,
		})
	}
	if th != nil && th.Budget != nil {
		warn, exceeded := th.Budget.RecordStep(0)
		if warn && th.Bus != nil {
			th.Bus.Publish(control.HarnessEvent{Kind: control.EventBudgetWarning, ToolName: toolName})
		}
		if exceeded {
			return fmt.Errorf("tool step budget exceeded")
		}
	}
	if th != nil && th.Doom != nil {
		tripped, hint := th.Doom.Record(toolName, argsJSON, errCode)
		if tripped {
			if th.Bus != nil {
				th.Bus.Publish(control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
			}
			return fmt.Errorf("doom loop circuit breaker: %s", hint)
		}
	}
	return err
}

func (th *TelemetryHooks) PublishDraftWidget(w *DraftWidget) {
	if th == nil || th.Bus == nil || w == nil {
		return
	}
	var sid, tid string
	if th.ActiveTurn != nil {
		sid, tid = th.ActiveTurn()
	}
	raw, _ := json.Marshal(w)
	th.Bus.Publish(control.HarnessEvent{
		Kind:             control.EventDraftWidgetUpdated,
		SessionID:        sid,
		TurnID:           tid,
		DraftID:          w.DraftID,
		DraftComponent:   w.Component,
		DraftStatus:      w.Status,
		DraftPayloadJSON: string(raw),
		DraftAsterML:     w.AsterMLPreview,
		DraftCommitted:   w.Committed,
	})
}

// DocApprovalPrompt carries pending document-write diff preview for ACI tools
// that commit to .md (reusing the exact HarnessGate approval flow).
type DocApprovalPrompt struct {
	URI          string
	ExpectedHash string
	DiffPreview  string
}

type DocApprovalState struct {
	Action         string
	ExpectedHash   string
	IdempotencyKey string
	OpsJSON        []byte
	ArgsJSON       string
}

type DocApprovalDecision struct {
	Approved bool
}

func init() {
	schema.Register[*DocApprovalPrompt]()
	schema.Register[*DocApprovalState]()
	schema.Register[*DocApprovalDecision]()
}

// BuildTools constructs all 13 Scientific ACI Eino tools with identical
// schemas, descriptions, and capabilities regardless of model identity or NL-Router arm.
func BuildTools(svc *Service, th *TelemetryHooks) []tool.BaseTool {
	descByName := map[string]string{}
	for _, entry := range ToolCatalog() {
		descByName[entry.ToolName] = entry.Description
	}
	return []tool.BaseTool{
		&aciReadOnlyTool{
			name:   "observe_workspace",
			desc:   descByName["observe_workspace"],
			params: map[string]*schema.ParameterInfo{"include_raw": {Type: schema.Boolean, Desc: "Include raw AsterML source text (default false)"}},
			svc:    svc,
			th:     th,
			run: func(ctx context.Context, argsJSON string) (Response, error) {
				var req ObserveWorkspaceReq
				if strings.TrimSpace(argsJSON) != "" && strings.TrimSpace(argsJSON) != "{}" {
					if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
						return Response{}, err
					}
				}
				return svc.ObserveWorkspace(ctx, req), nil
			},
		},
		&aciReadOnlyTool{
			name: "inspect_object",
			desc: descByName["inspect_object"],
			params: map[string]*schema.ParameterInfo{
				"object_id": {Type: schema.String, Desc: "Exact module/object ID (e.g. plate-1, gt-1, calc-1)"},
				"query":     {Type: schema.String, Desc: "Name/title search query if object_id is unknown"},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string) (Response, error) {
				var req InspectObjectReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return Response{}, err
				}
				return svc.InspectObject(ctx, req), nil
			},
		},
		&aciReadOnlyTool{
			name: "discover_tools",
			desc: descByName["discover_tools"],
			params: map[string]*schema.ParameterInfo{
				"query": {Type: schema.String, Desc: "Scientific task or keyword query"},
				"top_k": {Type: schema.Integer, Desc: "Max recommended tools to return (default 5)"},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string) (Response, error) {
				var req DiscoverToolsReq
				if strings.TrimSpace(argsJSON) != "" && strings.TrimSpace(argsJSON) != "{}" {
					if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
						return Response{}, err
					}
				}
				return svc.DiscoverTools(ctx, req), nil
			},
		},
		&aciReadOnlyTool{
			name: "discover_capabilities",
			desc: descByName["discover_capabilities"],
			params: map[string]*schema.ParameterInfo{
				"query":     {Type: schema.String, Desc: "Scientific task, domain, or component query (e.g. 'western blot', 'slide rack', 'thermocycler', 'mastermix')"},
				"wave":      {Type: schema.String, Desc: "Optional wave filter: 1-2 | 3 | 4 | 5 | 6 | all"},
				"component": {Type: schema.String, Desc: "Optional SC component code e.g. SC-04, SC-09, SC-21, SC-30"},
				"top_k":     {Type: schema.Integer, Desc: "Max capabilities to return (default 8)"},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string) (Response, error) {
				var req DiscoverCapabilitiesReq
				if strings.TrimSpace(argsJSON) != "" && strings.TrimSpace(argsJSON) != "{}" {
					if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
						return Response{}, err
					}
				}
				return svc.DiscoverCapabilities(ctx, req), nil
			},
		},
		&aciMutatingTool{
			name: "create_plate",
			desc: descByName["create_plate"],
			params: map[string]*schema.ParameterInfo{
				"title":          {Type: schema.String, Desc: "Plate/container title"},
				"format":         {Type: schema.Integer, Desc: "4, 6, 12, 24, 48, 96, or 384 (default 96 for plate)"},
				"topology":       {Type: schema.String, Desc: "plate | dish | rack_1d | cohort (default plate)"},
				"direction":      {Type: schema.String, Desc: "row | col layout fill direction (default row)"},
				"edge_blank":     {Type: schema.Boolean, Desc: "Reserve outer perimeter wells with role='edge_pbs' (PBS evaporation guard; never assay blank)"},
				"sample_linkage": {Type: schema.String, Desc: "Optional cross-plate sample linkage: shared_units | independent_units"},
				"step_id":        {Type: schema.String, Desc: "Optional step ID to insert into"},
				"groups": {
					Type: schema.Array,
					Desc: "Optional experimental groups to create and deterministically assign: [{name, role, condition, independent_n, technical_repeats, wells_needed}]",
					ElemInfo: &schema.ParameterInfo{
						Type: schema.Object,
						SubParams: map[string]*schema.ParameterInfo{
							"id":                {Type: schema.String},
							"name":              {Type: schema.String, Required: true},
							"role":              {Type: schema.String, Desc: "control | treatment | vehicle | blank | comparator | reference"},
							"condition":         {Type: schema.String},
							"independent_n":     {Type: schema.Integer},
							"technical_repeats": {Type: schema.Integer},
							"wells_needed":      {Type: schema.Integer},
						},
					},
				},
				"expected_hash":   {Type: schema.String, Desc: "Optional expected doc_hash"},
				"idempotency_key": {Type: schema.String, Desc: "Optional idempotency key"},
			},
			svc: svc,
			th:  th,
			prepare: func(argsJSON string) (string, string, []tx.EditOp, error) {
				var req CreatePlateReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return "", "", nil, err
				}
				ops, _, _, err := svc.buildCreatePlateOps(req)
				return req.ExpectedHash, req.IdemKey, ops, err
			},
			afterCommit: func(_ context.Context, argsJSON string, res tx.CommitResult) Response {
				var req CreatePlateReq
				_ = json.Unmarshal([]byte(argsJSON), &req)
				_, doc, graph, hash, _ := svc.readSourceAndDoc()
				return Response{
					OK: true, Status: StatusCommitted, Action: "create_plate", Scope: ScopeDocument, DocHash: hash,
					ObjectRefs: res.AffectedIDs,
					Result:     map[string]any{"created_ids": res.CreatedIDs, "title": req.Title, "format": req.Format, "edge_blank": req.EdgeBlank},
					Delta:      &DeltaSummary{CreatedIDs: res.CreatedIDs, AffectedIDs: res.AffectedIDs, DiffSummary: res.DiffSummary},
					Diagnostics: collectDiagnostics(doc, graph),
				}
			},
		},
		&aciMutatingTool{
			name: "assign_samples",
			desc: descByName["assign_samples"],
			params: map[string]*schema.ParameterInfo{
				"plate_id":          {Type: schema.String, Required: true, Desc: "Target plate ID"},
				"group_id":          {Type: schema.String, Desc: "Existing group ID"},
				"group_name":        {Type: schema.String, Desc: "Group name (used to find or create group if group_id omitted)"},
				"group_role":        {Type: schema.String, Desc: "control | treatment | vehicle | blank | comparator | reference"},
				"independent_n":     {Type: schema.Integer, Desc: "Biological independent unit count n"},
				"technical_repeats": {Type: schema.Integer, Desc: "Technical replicate count"},
				"wells":             {Type: schema.Array, Required: true, Desc: "List of well coordinates e.g. [\"B2\",\"B3\"]", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
				"role":              {Type: schema.String, Desc: "Well role: sample | blank | vehicle | positive_control | negative_control | standard | ntc | edge_pbs"},
				"sample_id":         {Type: schema.String, Desc: "Optional single sample ID applied to assigned wells"},
				"samples":           {Type: schema.Object, Desc: "Optional per-well biological sample_id map e.g. {\"B2\":\"ctrl-1\"}"},
				"replicates":        {Type: schema.Object, Desc: "Optional per-well technical replicate index map e.g. {\"B2\":1}"},
				"pinned_wells":      {Type: schema.Array, Desc: "Optional wells to pin against auto-relayout", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
				"sample_linkage":    {Type: schema.String, Desc: "Optional cross-plate linkage: shared_units | independent_units"},
				"factors":           {Type: schema.Object, Desc: "Optional orthogonal factor key-value strings"},
				"expected_hash":     {Type: schema.String},
				"idempotency_key":   {Type: schema.String},
			},
			svc: svc,
			th:  th,
			prepare: func(argsJSON string) (string, string, []tx.EditOp, error) {
				var req AssignSamplesReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return "", "", nil, err
				}
				ops, err := svc.buildAssignSamplesOps(req)
				return req.ExpectedHash, req.IdemKey, ops, err
			},
			afterCommit: func(_ context.Context, argsJSON string, res tx.CommitResult) Response {
				var req AssignSamplesReq
				_ = json.Unmarshal([]byte(argsJSON), &req)
				_, doc, graph, hash, _ := svc.readSourceAndDoc()
				return Response{
					OK: true, Status: StatusCommitted, Action: "assign_samples", Scope: ScopeDocument, DocHash: hash,
					ObjectRefs: res.AffectedIDs,
					Result:     map[string]any{"plate_id": req.PlateID, "wells": normWells(req.Wells)},
					Delta:      &DeltaSummary{CreatedIDs: res.CreatedIDs, AffectedIDs: res.AffectedIDs, DiffSummary: res.DiffSummary},
					Diagnostics: collectDiagnostics(doc, graph),
				}
			},
		},
		&aciComputeTool{
			name: "calculate_seeding",
			desc: descByName["calculate_seeding"],
			params: map[string]*schema.ParameterInfo{
				"draft_id":                   {Type: schema.String, Desc: "Optional existing draft ID to update in-place cleanly across revisions"},
				"title":                     {Type: schema.String},
				"plate_id":                  {Type: schema.String, Desc: "Optional plate ID for OperationTargetRef well resolution"},
				"target_scope":              {Type: schema.String, Desc: "cell_seeded_wells | all_occupied_wells | specific_groups | explicit_selection"},
				"group_ids":                 {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.String}},
				"explicit_wells":            {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.String}},
				"target_well_count":         {Type: schema.Integer, Desc: "Number of target wells (optional if plate_id or draft_id provided)"},
				"target_cells_per_well":     {Type: schema.Number, Desc: "Target cells per well (required for new draft; optional when patching existing draft_id)"},
				"volume_per_well_ul":        {Type: schema.Number, Desc: "Suspension volume per well in uL (required for new draft; optional when patching existing draft_id)"},
				"overage_pct":               {Type: schema.Number},
				"actual_stock_cells_per_ml": {Type: schema.Number, Desc: "Measured stock density (cells/mL); omit if not yet counted"},
				"available_stock_volume_ul": {Type: schema.Number},
				"square_counts":             {Type: schema.Array, Desc: "Hemocytometer live square counts", ElemInfo: &schema.ParameterInfo{Type: schema.Integer}},
				"dead_counts":               {Type: schema.Array, Desc: "Hemocytometer dead square counts", ElemInfo: &schema.ParameterInfo{Type: schema.Integer}},
				"dilution_factor":           {Type: schema.Number, Desc: "Hemocytometer dilution factor (default 1)"},
				"commit":                    {Type: schema.Boolean, Desc: "Default false (chat_draft); set true to write calculator block to formal document"},
				"step_id":                   {Type: schema.String},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string, forceDraftOnly bool) (Response, error) {
				var req CalculateSeedingReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return Response{}, err
				}
				if forceDraftOnly {
					req.Commit = false
				}
				return svc.CalculateSeeding(ctx, req), nil
			},
		},
		&aciComputeTool{
			name: "prepare_solution",
			desc: descByName["prepare_solution"],
			params: map[string]*schema.ParameterInfo{
				"draft_id":             {Type: schema.String, Desc: "Optional existing draft ID to update in-place across revisions (omitted parameters are inherited)"},
				"title":                {Type: schema.String},
				"mode":                 {Type: schema.String, Desc: "ratio_dilution | c1v1 | mass_conc | molarity"},
				"stock_name":           {Type: schema.String},
				"diluent_name":         {Type: schema.String},
				"ratio_denom":          {Type: schema.Number, Desc: "N in 1:N simple dilution (e.g. 200)"},
				"volume_per_target_ul": {Type: schema.Number, Desc: "Per-target working volume in uL; manual mode requires target_count > 0 (or plate_id scope)"},
				"target_count":         {Type: schema.Integer, Desc: "Target well/sample count (required for per-target manual dilution; must match plate scope if plate_id is passed)"},
				"overage_pct":          {Type: schema.Number},
				"plate_id":             {Type: schema.String, Desc: "Optional plate ID; pass target_scope='specific_groups'+group_ids or explicit_wells when targeting a subset (mismatched final_volume triggers SCOPE_CONFLICT)"},
				"target_scope":         {Type: schema.String, Desc: "all_occupied_wells | cell_seeded_wells | specific_groups | explicit_selection"},
				"group_ids":            {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.String}},
				"stock_conc":           {Type: schema.Number},
				"stock_unit":           {Type: schema.String},
				"target_conc":          {Type: schema.Number},
				"target_unit":          {Type: schema.String},
				"final_volume":         {Type: schema.Number, Desc: "Total working volume (must match resolved plate scope if both plate_id and volume_per_target_ul are provided)"},
				"final_volume_unit":    {Type: schema.String},
				"mw":                   {Type: schema.Number, Desc: "Molecular weight (g/mol) when converting mass <-> molar concentration"},
				"commit":               {Type: schema.Boolean, Desc: "Default false (chat_draft); set true to commit calculator to formal document"},
				"step_id":              {Type: schema.String},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string, forceDraftOnly bool) (Response, error) {
				var req PrepareSolutionReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return Response{}, err
				}
				if forceDraftOnly {
					req.Commit = false
				}
				return svc.PrepareSolution(ctx, req), nil
			},
		},
		&aciComputeTool{
			name: "serial_dilution",
			desc: descByName["serial_dilution"],
			params: map[string]*schema.ParameterInfo{
				"draft_id":                   {Type: schema.String, Desc: "Optional existing draft ID to update in-place (omitted parameters are inherited)"},
				"title":                      {Type: schema.String},
				"top_concentration":          {Type: schema.Number, Desc: "Highest serial concentration (e.g. 100; optional when patching existing draft_id)"},
				"concentration_unit":         {Type: schema.String, Desc: "Unit for top_concentration (e.g. uM, ng/mL)"},
				"dilution_factor":            {Type: schema.Number, Desc: "Fold dilution between adjacent levels (e.g. 2; optional when patching existing draft_id)"},
				"steps":                      {Type: schema.Integer, Desc: "Number of non-zero concentration levels (e.g. 6; optional when patching existing draft_id)"},
				"volume_per_well_ul":         {Type: schema.Number, Desc: "Volume required for ONE single well/replicate in uL (do NOT pre-multiply by replicates or add dead volume)"},
				"replicates_per_concentration": {Type: schema.Integer, Desc: "Number of replicate wells per concentration level (default 1)"},
				"dead_volume_per_step_ul":    {Type: schema.Number, Desc: "Extra dead volume per concentration level in uL (added once per step after volume_per_well_ul * replicates_per_concentration)"},
				"include_zero":               {Type: schema.Boolean, Desc: "Include an additional 0-concentration vehicle blank step"},
				"mode":                       {Type: schema.String, Desc: "minimal_waste (default) | equal_volume_discard"},
				"target_wells":               {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.String}},
				"commit":                     {Type: schema.Boolean},
				"step_id":                    {Type: schema.String},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string, forceDraftOnly bool) (Response, error) {
				var req SerialDilutionReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return Response{}, err
				}
				if strings.TrimSpace(req.DraftID) != "" && svc != nil && svc.cfg.Drafts != nil {
					var raw map[string]json.RawMessage
					if json.Unmarshal([]byte(argsJSON), &raw) == nil {
						if _, hasIZ := raw["include_zero"]; !hasIZ {
							if prev, ok := svc.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok && prev.Component == "SC-13" {
								var prevRes struct {
									IncludeZero bool `json:"include_zero"`
								}
								if json.Unmarshal(prev.ResultJSON, &prevRes) == nil {
									req.IncludeZero = prevRes.IncludeZero
								}
							}
						}
					}
				}
				if forceDraftOnly {
					req.Commit = false
				}
				return svc.SerialDilution(ctx, req), nil
			},
		},
		&aciComputeTool{
			name: "fit_standard_curve",
			desc: descByName["fit_standard_curve"],
			params: map[string]*schema.ParameterInfo{
				"title":        {Type: schema.String},
				"model":        {Type: schema.String, Desc: "ols | wls_1_x | wls_1_x2 | 4pl (default ols)"},
				"conc_unit":    {Type: schema.String},
				"signal_label": {Type: schema.String},
				"standards": {
					Type: schema.Array, Required: true,
					ElemInfo: &schema.ParameterInfo{
						Type: schema.Object,
						SubParams: map[string]*schema.ParameterInfo{
							"conc":     {Type: schema.Number, Required: true},
							"signal":   {Type: schema.Number, Required: true},
							"excluded": {Type: schema.Boolean},
						},
					},
				},
				"unknowns": {
					Type: schema.Array,
					ElemInfo: &schema.ParameterInfo{
						Type: schema.Object,
						SubParams: map[string]*schema.ParameterInfo{
							"sample_id":       {Type: schema.String, Required: true},
							"signal":          {Type: schema.Number, Required: true},
							"dilution_factor": {Type: schema.Number},
						},
					},
				},
				"commit":  {Type: schema.Boolean},
				"step_id": {Type: schema.String},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string, forceDraftOnly bool) (Response, error) {
				var req FitStandardCurveReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return Response{}, err
				}
				if forceDraftOnly {
					req.Commit = false
				}
				return svc.FitStandardCurve(ctx, req), nil
			},
		},
		&aciReadOnlyTool{
			name: "analyze_readout",
			desc: descByName["analyze_readout"],
			params: map[string]*schema.ParameterInfo{
				"title":              {Type: schema.String},
				"kind":               {Type: schema.String, Required: true, Desc: "cck8 | dose_response | qpcr | plate_heatmap"},
				"data_table_id":      {Type: schema.String, Desc: "Document data_table ID to load rows from"},
				"plate_id":           {Type: schema.String},
				"value_column":       {Type: schema.String},
				"control_group":      {Type: schema.String},
				"blank_mode":         {Type: schema.String, Desc: "none | already_subtracted | group | fixed_value"},
				"blank_group":        {Type: schema.String},
				"blank_value":        {Type: schema.Number},
				"sample_linkage":     {Type: schema.String, Desc: "shared_units | independent_units (required for multi-plate CCK-8)"},
				"normalization_mode": {Type: schema.String, Desc: "ratio_to_control | blank_subtracted_viability"},
				"target_gene":        {Type: schema.String},
				"reference_gene":     {Type: schema.String},
				"calibrator_sample":  {Type: schema.String},
				"group":              {Type: schema.String},
				"dose_unit":          {Type: schema.String},
				"cells": {
					Type: schema.Array,
					ElemInfo: &schema.ParameterInfo{
						Type: schema.Object,
						SubParams: map[string]*schema.ParameterInfo{
							"plate_id": {Type: schema.String},
							"group":    {Type: schema.String},
							"sample_id":{Type: schema.String},
							"gene":     {Type: schema.String},
							"value":    {Type: schema.Number},
							"status":   {Type: schema.String, Desc: "raw | missing | invalid | undetected | excluded"},
						},
					},
				},
				"dose_points": {
					Type: schema.Array,
					ElemInfo: &schema.ParameterInfo{
						Type: schema.Object,
						SubParams: map[string]*schema.ParameterInfo{
							"dose":      {Type: schema.Number, Required: true},
							"response":  {Type: schema.Number, Required: true},
							"group":     {Type: schema.String},
							"replicate": {Type: schema.Integer},
							"excluded":  {Type: schema.Boolean},
						},
					},
				},
			},
			svc: svc,
			th:  th,
			run: func(ctx context.Context, argsJSON string) (Response, error) {
				var req AnalyzeReadoutReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return Response{}, err
				}
				return svc.AnalyzeReadout(ctx, req), nil
			},
		},
		&aciMutatingTool{
			name: "insert_component",
			desc: descByName["insert_component"],
			params: map[string]*schema.ParameterInfo{
				"kind":    {Type: schema.String, Required: true, Desc: "step | param_table | checklist | timer | data_table | group_table | calculator | prose | plate | figure | attachment | subflow"},
				"title":   {Type: schema.String, Desc: "Human-readable component title"},
				"step_id": {Type: schema.String, Desc: "Optional enclosing step ID"},
				"preset":  {Type: schema.String, Desc: "Optional step preset (blank|standard|timed|capture|analysis|substep) or Wave 3-6 block preset (e.g. thermocycler, group_mastermix, wb_membrane_cut, allocation_matrix, proportional_timeline, image_compare, factorial_matrix, workflow_dag, aliquot_transfer, qc_gate, schedule_calendar, group_compare, randomization_blinding, centrifuge_calc, molarity_calc, reagent_budget, multilayer_stack, quantitative_canvas, conceptual_schematic). XC-2026-007 boundary: use workflow_dag/qc_gate/multilayer_stack for executable steps/QC-blocking/thickness constraints; conceptual_schematic for non-quantitative free-form SVG; static/conceptual diagrams & CONSORT sankey-beta/radar-beta use ```mermaid fences (validate via act mermaid.validate), never masquerading as quantitative stats."},
				"index":   {Type: schema.Integer},
				"props": {
					Type: schema.Object,
					Desc: "Component fields. timer: {mode:'countdown'|'stopwatch'|'cycle', duration:{value:16,unit:'h'}, phases:[...], rounds:35}; param_table: {rows:[{key,label,value,unit}]}; checklist: {items:[{id,label,done}]}; data_table: {columns:[{key,label,value_kind}],rows:[...]}; prose: {markdown:'...'}",
					SubParams: map[string]*schema.ParameterInfo{
						"mode": {Type: schema.String, Desc: "For timer: countdown | stopwatch | cycle; for calculator: formula | dilution | group_mastermix | serial_dilution | standard_curve"},
						"duration": {
							Type: schema.Object,
							Desc: "For countdown timer: {value: number, unit: 's'|'min'|'h'} e.g. {value: 16, unit: 'h'}",
							SubParams: map[string]*schema.ParameterInfo{
								"value": {Type: schema.Number, Required: true},
								"unit":  {Type: schema.String, Required: true, Desc: "s | min | h"},
							},
						},
						"rounds": {Type: schema.Integer, Desc: "For cycle timer (e.g. PCR cycles)"},
						"phases": {
							Type: schema.Array,
							Desc: "For cycle timer: [{name, duration:{value,unit}, temp_c}]",
							ElemInfo: &schema.ParameterInfo{
								Type: schema.Object,
								SubParams: map[string]*schema.ParameterInfo{
									"name": {Type: schema.String, Required: true},
									"duration": {
										Type: schema.Object,
										SubParams: map[string]*schema.ParameterInfo{
											"value": {Type: schema.Number},
											"unit":  {Type: schema.String},
										},
									},
									"temp_c": {Type: schema.Number},
								},
							},
						},
						"rows": {
							Type: schema.Array,
							Desc: "For param_table: [{key,label,value,unit}]; for data_table: row objects",
							ElemInfo: &schema.ParameterInfo{Type: schema.Object},
						},
						"items": {
							Type: schema.Array,
							Desc: "For checklist: [{id,label,done}]",
							ElemInfo: &schema.ParameterInfo{
								Type: schema.Object,
								SubParams: map[string]*schema.ParameterInfo{
									"id":    {Type: schema.String},
									"label": {Type: schema.String, Required: true},
									"done":  {Type: schema.Boolean},
								},
							},
						},
						"columns": {
							Type: schema.Array,
							Desc: "For data_table: [{key,label,value_kind}]",
							ElemInfo: &schema.ParameterInfo{Type: schema.Object},
						},
						"markdown": {Type: schema.String, Desc: "For prose: Markdown content"},
					},
				},
				"expected_hash":   {Type: schema.String},
				"idempotency_key": {Type: schema.String},
			},
			svc: svc,
			th:  th,
			prepare: func(argsJSON string) (string, string, []tx.EditOp, error) {
				var req InsertComponentReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return "", "", nil, err
				}
				ops, err := svc.buildInsertComponentOps(req)
				return req.ExpectedHash, req.IdemKey, ops, err
			},
			afterCommit: func(_ context.Context, argsJSON string, res tx.CommitResult) Response {
				var req InsertComponentReq
				_ = json.Unmarshal([]byte(argsJSON), &req)
				_, doc, graph, hash, _ := svc.readSourceAndDoc()
				return Response{
					OK: true, Status: StatusCommitted, Action: "insert_component", Scope: ScopeDocument, DocHash: hash,
					ObjectRefs: res.AffectedIDs,
					Result:     map[string]any{"kind": req.Kind, "created_ids": res.CreatedIDs},
					Delta:      &DeltaSummary{CreatedIDs: res.CreatedIDs, AffectedIDs: res.AffectedIDs, DiffSummary: res.DiffSummary},
					Diagnostics: collectDiagnostics(doc, graph),
				}
			},
		},
		&aciMutatingTool{
			name: "update_component",
			desc: descByName["update_component"],
			params: map[string]*schema.ParameterInfo{
				"module_id":       {Type: schema.String, Required: true, Desc: "Target module ID (e.g. cl-1, pt-1, plate-1)"},
				"step_id":         {Type: schema.String},
				"lab_action":      {Type: schema.String, Desc: "Optional Lab Mode safe action: lab.check (checklist item) | lab.param_actual (measured param) | lab.plate_exclude (exclude/unexclude wells) | doc.append_note"},
				"props": {
					Type:     schema.Object,
					Required: true,
					Desc:     "Fields to update. For lab_action='lab.check': {item_id:'chk-1', done:true, note:'...'}; for lab.param_actual: {key:'temp', actual:37.5, note:'...'}; for lab.plate_exclude: {wells:['B2'], excluded:true}; for block.update: target module fields e.g. {rows:[...]}",
					SubParams: map[string]*schema.ParameterInfo{
						"item_id":  {Type: schema.String, Desc: "Checklist item ID for lab.check"},
						"done":     {Type: schema.Boolean, Desc: "Completion flag for lab.check"},
						"note":     {Type: schema.String, Desc: "Optional lab note"},
						"key":      {Type: schema.String, Desc: "Parameter key for lab.param_actual"},
						"actual":   {Type: schema.String, Desc: "Measured value for lab.param_actual"},
						"wells":    {Type: schema.Array, Desc: "Well IDs for lab.plate_exclude", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
						"excluded": {Type: schema.Boolean, Desc: "Exclude flag for lab.plate_exclude"},
						"rows":     {Type: schema.Array, Desc: "Updated table rows for block.update", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
					},
				},
				"expected_hash":   {Type: schema.String},
				"idempotency_key": {Type: schema.String},
			},
			svc: svc,
			th:  th,
			prepare: func(argsJSON string) (string, string, []tx.EditOp, error) {
				var req UpdateComponentReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return "", "", nil, err
				}
				ops, err := svc.buildUpdateComponentOps(req)
				return req.ExpectedHash, req.IdemKey, ops, err
			},
			afterCommit: func(_ context.Context, _ string, res tx.CommitResult) Response {
				_, doc, graph, hash, _ := svc.readSourceAndDoc()
				return Response{
					OK: true, Status: StatusCommitted, Action: "update_component", Scope: ScopeDocument, DocHash: hash,
					ObjectRefs: res.AffectedIDs,
					Delta:      &DeltaSummary{CreatedIDs: res.CreatedIDs, AffectedIDs: res.AffectedIDs, DiffSummary: res.DiffSummary},
					Diagnostics: collectDiagnostics(doc, graph),
				}
			},
		},
	}
}

type aciReadOnlyTool struct {
	name   string
	desc   string
	params map[string]*schema.ParameterInfo
	svc    *Service
	th     *TelemetryHooks
	run    func(ctx context.Context, argsJSON string) (Response, error)
}

func (t *aciReadOnlyTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name:        t.name,
		Desc:        t.desc,
		ParamsOneOf: schema.NewParamsOneOfByParams(t.params),
	}, nil
}

func (t *aciReadOnlyTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.th.preCheck(t.name); err != nil {
		return "", err
	}
	start := time.Now()
	resp, err := t.run(ctx, argsJSON)
	if err != nil {
		return "", t.th.record(t.name, argsJSON, start, "", fmt.Errorf("[INVALID_ARGS] %w", err))
	}
	if resp.DraftWidget != nil && (t.svc == nil || t.svc.cfg.OnDraftUpdated == nil) {
		t.th.PublishDraftWidget(resp.DraftWidget)
	}
	out := resp.ToModelResult().CompactJSON()
	var toolErr error
	if !resp.OK && resp.Error != nil && resp.Status == StatusError {
		toolErr = fmt.Errorf("[%s] %s", resp.Error.Code, resp.Error.Message)
	}
	txCommitted := resp.OK && resp.Status == StatusCommitted && resp.Delta != nil
	var txAffected []string
	if txCommitted {
		txAffected = resp.Delta.AffectedIDs
	}
	return out, t.th.recordTx(t.name, argsJSON, start, out, txCommitted, txAffected, toolErr)
}

type aciComputeTool struct {
	name   string
	desc   string
	params map[string]*schema.ParameterInfo
	svc    *Service
	th     *TelemetryHooks
	run    func(ctx context.Context, argsJSON string, forceDraftOnly bool) (Response, error)
}

func (t *aciComputeTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name:        t.name,
		Desc:        t.desc,
		ParamsOneOf: schema.NewParamsOneOfByParams(t.params),
	}, nil
}

func (t *aciComputeTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.th.preCheck(t.name); err != nil {
		return "", err
	}
	start := time.Now()
	wasInterrupted, hasState, st := tool.GetInterruptState[*DocApprovalState](ctx)
	if !wasInterrupted {
		var commitProbe struct {
			Commit bool `json:"commit"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &commitProbe)
		if commitProbe.Commit && t.svc != nil && t.svc.modeLab() {
			resp := blockedResp(t.name, "MODE_BLOCKED", tx.ErrModeLabShield.Error(), "switch to Edit Mode before committing calculator modules; omit commit=true for a chat draft")
			out := resp.ToModelResult().CompactJSON()
			return out, t.th.record(t.name, argsJSON, start, out, nil)
		}
		if commitProbe.Commit && t.svc != nil && t.svc.cfg.AlwaysAskEdit {
			previewResp, err := t.run(ctx, argsJSON, true)
			if err != nil {
				return "", t.th.record(t.name, argsJSON, start, "", fmt.Errorf("[INVALID_ARGS] %w", err))
			}
			if previewResp.DraftWidget != nil && t.svc.cfg.OnDraftUpdated == nil {
				t.th.PublishDraftWidget(previewResp.DraftWidget)
			}
			if !previewResp.OK || previewResp.Status == StatusDraftWaitingInput || previewResp.Status == StatusBlocked {
				out := previewResp.ToModelResult().CompactJSON()
				return out, t.th.record(t.name, argsJSON, start, out, nil)
			}
			expHash := t.svc.diskHash()
			idemKey := newIdempotencyKey(t.name)
			previewText := fmt.Sprintf("Commit %s calculator block to formal .md", t.name)
			if previewResp.DraftWidget != nil {
				if previewResp.DraftWidget.Title != "" {
					previewText = fmt.Sprintf("Commit calculator %q (%s)", previewResp.DraftWidget.Title, previewResp.DraftWidget.Component)
				}
				if previewResp.DraftWidget.AsterMLPreview != "" {
					previewText += "\n" + previewResp.DraftWidget.AsterMLPreview
				}
			}
			return "", tool.StatefulInterrupt(ctx,
				&DocApprovalPrompt{URI: "asterml://current", ExpectedHash: expHash, DiffPreview: previewText},
				&DocApprovalState{Action: t.name, ExpectedHash: expHash, IdempotencyKey: idemKey, ArgsJSON: argsJSON},
			)
		}
		resp, err := t.run(ctx, argsJSON, false)
		if err != nil {
			return "", t.th.record(t.name, argsJSON, start, "", fmt.Errorf("[INVALID_ARGS] %w", err))
		}
		if resp.DraftWidget != nil && (t.svc == nil || t.svc.cfg.OnDraftUpdated == nil) {
			t.th.PublishDraftWidget(resp.DraftWidget)
		}
		out := resp.ToModelResult().CompactJSON()
		var toolErr error
		if !resp.OK && resp.Error != nil && resp.Status == StatusError {
			toolErr = fmt.Errorf("[%s] %s", resp.Error.Code, resp.Error.Message)
		}
		txCommitted := resp.OK && resp.Status == StatusCommitted && resp.Delta != nil
		var txAffected []string
		if txCommitted {
			txAffected = resp.Delta.AffectedIDs
		}
		return out, t.th.recordTx(t.name, argsJSON, start, out, txCommitted, txAffected, toolErr)
	}
	if !hasState {
		return "", fmt.Errorf("missing ACI compute approval interrupt state")
	}
	usedArgs := st.ArgsJSON
	if strings.TrimSpace(usedArgs) == "" {
		usedArgs = argsJSON
	}
	isResume, hasData, ans := tool.GetResumeContext[*DocApprovalDecision](ctx)
	if !isResume || !hasData || !ans.Approved {
		resp := blockedResp(t.name, "DECLINED_BY_USER", "document write declined by user", "kept as chat_draft without mutating formal document")
		out := resp.ToModelResult().CompactJSON()
		return out, t.th.record(t.name, usedArgs, start, out, nil)
	}
	resp, err := t.run(withApprovedCommit(ctx), usedArgs, false)
	if err != nil {
		return "", t.th.record(t.name, usedArgs, start, "", err)
	}
	if resp.DraftWidget != nil && (t.svc == nil || t.svc.cfg.OnDraftUpdated == nil) {
		t.th.PublishDraftWidget(resp.DraftWidget)
	}
	out := resp.ToModelResult().CompactJSON()
	var toolErr error
	if !resp.OK && resp.Error != nil && resp.Status == StatusError {
		toolErr = fmt.Errorf("[%s] %s", resp.Error.Code, resp.Error.Message)
	}
	txCommitted := resp.OK && resp.Status == StatusCommitted && resp.Delta != nil
	var txAffected []string
	if txCommitted {
		txAffected = resp.Delta.AffectedIDs
	}
	return out, t.th.recordTx(t.name, usedArgs, start, out, txCommitted, txAffected, toolErr)
}

type aciMutatingTool struct {
	name        string
	desc        string
	params      map[string]*schema.ParameterInfo
	svc         *Service
	th          *TelemetryHooks
	prepare     func(argsJSON string) (expectedHash, idemKey string, ops []tx.EditOp, err error)
	afterCommit func(ctx context.Context, argsJSON string, res tx.CommitResult) Response
}

func (t *aciMutatingTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name:        t.name,
		Desc:        t.desc,
		ParamsOneOf: schema.NewParamsOneOfByParams(t.params),
	}, nil
}

func (t *aciMutatingTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.th.preCheck(t.name); err != nil {
		return "", err
	}
	start := time.Now()
	wasInterrupted, hasState, st := tool.GetInterruptState[*DocApprovalState](ctx)
	if !wasInterrupted {
		expHash, idemKey, ops, err := t.prepare(argsJSON)
		if err != nil {
			msg := err.Error()
			if strings.HasPrefix(msg, "LOCKED_RECORDED_DATA") || strings.HasPrefix(msg, "PINNED_WELLS_LOCKED") || strings.Contains(msg, tx.ErrModeLabShield.Error()) {
				resp := blockedResp(t.name, "GUARDRAIL_BLOCKED", msg, "respect recorded-data locks, pinned wells, and ModeLab")
				out := resp.ToModelResult().CompactJSON()
				return out, t.th.record(t.name, argsJSON, start, out, nil)
			}
			return "", t.th.record(t.name, argsJSON, start, "", err)
		}
		if expHash == "" {
			expHash = t.svc.diskHash()
		}
		if idemKey == "" {
			idemKey = newIdempotencyKey(t.name)
		}
		diff, err := t.svc.previewOps(expHash, ops)
		if err != nil {
			return "", t.th.record(t.name, argsJSON, start, "", err)
		}
		if t.svc != nil && t.svc.cfg.AutoApproveEdit && !t.svc.cfg.AlwaysAskEdit {
			res, err := t.svc.commitOpsApproved(expHash, idemKey, ops)
			if err != nil {
				return "", t.th.record(t.name, argsJSON, start, "", err)
			}
			resp := t.afterCommit(ctx, argsJSON, res)
			out := resp.ToModelResult().CompactJSON()
			return out, t.th.recordTx(t.name, argsJSON, start, out, true, res.AffectedIDs, nil)
		}
		opsJSON, _ := json.Marshal(ops)
		return "", tool.StatefulInterrupt(ctx,
			&DocApprovalPrompt{URI: "asterml://current", ExpectedHash: expHash, DiffPreview: diff},
			&DocApprovalState{Action: t.name, ExpectedHash: expHash, IdempotencyKey: idemKey, OpsJSON: opsJSON, ArgsJSON: argsJSON},
		)
	}
	if !hasState {
		return "", fmt.Errorf("missing ACI edit interrupt state")
	}
	isResume, hasData, ans := tool.GetResumeContext[*DocApprovalDecision](ctx)
	usedArgs := st.ArgsJSON
	if strings.TrimSpace(usedArgs) == "" {
		usedArgs = argsJSON
	}
	if !isResume || !hasData || !ans.Approved {
		resp := blockedResp(t.name, "DECLINED_BY_USER", "document write declined by user", "no changes committed")
		out := resp.ToModelResult().CompactJSON()
		return out, t.th.record(t.name, usedArgs, start, out, nil)
	}
	var ops []tx.EditOp
	if err := json.Unmarshal(st.OpsJSON, &ops); err != nil {
		return "", t.th.record(t.name, usedArgs, start, "", err)
	}
	res, err := t.svc.commitOpsApproved(st.ExpectedHash, st.IdempotencyKey, ops)
	if err != nil {
		return "", t.th.record(t.name, usedArgs, start, "", err)
	}
	resp := t.afterCommit(ctx, usedArgs, res)
	out := resp.ToModelResult().CompactJSON()
	return out, t.th.recordTx(t.name, usedArgs, start, out, true, res.AffectedIDs, nil)
}
