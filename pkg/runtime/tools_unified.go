package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	modelpkg "github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// AgentStore stores structured outputs produced by delegated read-only subagents
// so the main session can reference them cleanly via read("agent://<id>").
type AgentStore struct {
	mu      sync.RWMutex
	outputs map[string]string
}

func NewAgentStore() *AgentStore {
	return &AgentStore{outputs: make(map[string]string)}
}

func (s *AgentStore) Put(id, jsonOut string) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	if s.outputs == nil {
		s.outputs = make(map[string]string)
	}
	s.outputs[id] = jsonOut
	s.mu.Unlock()
}

func (s *AgentStore) Get(id string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.RLock()
	v, ok := s.outputs[id]
	s.mu.RUnlock()
	return v, ok
}

func (s *AgentStore) ListIDs() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := make([]string, 0, len(s.outputs))
	for k := range s.outputs {
		out = append(out, k)
	}
	s.mu.RUnlock()
	return out
}

// buildUnifiedTools constructs the converged 6 minimal scientific primitives:
//
//  1. read     (pure URL read via SchemeRegistry: asterml/obj/ledger/vault/pantry/vivarium/calendar/timer/run/labguide/gallery/krt/ui/app/cfg/help/skill/source/capability/agent/cmd/doi/pmid/pmc/mcp/rrid/pubchem/reagent/scheme/https)
//  2. edit     (atomic .md document & ledger mutations + backward-compatible legacy workspace URI edits)
//  3. act      (domain-scoped app & workspace control across vivarium, pantry, calendar, gallery, krt, timer, run, vault, ui, cfg)
//  4. eval     (desktop native Python/R/Shell under ApprovalMode with seamless pure-Go goja JS fallback; mobile pure-Go goja JS only; side-channel media artifact discovery)
//  5. delegate (first-class read-only subagent reusing runLoop)
//  6. ask_user (structured human-in-the-loop confirmation/choice card)
//
// Legacy 75-param `compute` and 10.8 KB 69-component `viz` JSON DSL tools are
// retired from the LLM tool surface to eliminate cold-prefix prompt tax and
// high schema-error rates.
func buildUnifiedTools(h *ScientificHarness, cfg HarnessConfig, effectiveHost *host.Host, reg *skills.Registry, mcpReg *mcp.Registry) []LoopTool {
	readTool := &ReadTool{
		Router:          cfg.Router,
		Doc:             cfg.Doc,
		Docs:            effectiveHost.Docs,
		Viz:             effectiveHost.Viz,
		Workspace:       effectiveHost.Workspace,
		WorkspaceLedger: cfg.Workspace,
		Skills:          reg,
		MCP:             mcpReg,
		SpillMaxByte:    12 * 1024,
		Telemetry:       nil, // unified middleware owns telemetry
	}
	editTool := &EditTool{
		Doc:             cfg.Doc,
		Docs:            effectiveHost.Docs,
		Gate:            cfg.Gate,
		WorkspaceLedger: cfg.Workspace,
		Telemetry:       nil, // unified middleware owns telemetry
		AlwaysAskEdit:   cfg.AlwaysAskEdit,
		AutoApproveEdit: cfg.AutoApproveEdit,
	}

	readInfo := unifiedReadToolInfo(readTool)

	editInfo := unifiedEditToolInfo()

	onAskConfirmed := func(question, answer string) {
		q := strings.TrimSpace(question)
		a := strings.TrimSpace(answer)
		if q == "" && a == "" {
			return
		}
		summary := a
		if q != "" && a != "" {
			summary = fmt.Sprintf("%s -> %s", q, a)
		} else if q != "" {
			summary = q
		}
		if h != nil && h.Tree != nil {
			_, _ = h.Tree.Append(tx.SessionEntry{
				Kind:     "confirmed_decision",
				Role:     "user",
				ToolName: "ask_user",
				Question: q,
				Answer:   a,
				Content:  summary,
				DocHash:  h.docHash(),
			})
		}
		if cfg.Workspace != nil {
			keySeed := strings.ToLower(q)
			if keySeed == "" {
				keySeed = strings.ToLower(a)
			}
			entry := WorkspaceEntry{
				ID:        "dec-" + shortHash(hashText(keySeed)),
				Kind:      StateConfirmedDecision,
				Summary:   summary,
				SourceURI: "ask_user://decision",
			}
			if err := cfg.Workspace.Upsert(entry); err == nil && h != nil && h.Bus != nil {
				if snap, serr := cfg.Workspace.SnapshotJSON(); serr == nil {
					sid, tid := h.telemetry.activeTurn()
					h.Bus.Publish(control.HarnessEvent{
						Kind:       control.EventLedgerUpdated,
						SessionID:  sid,
						TurnID:     tid,
						ToolName:   "ask_user",
						LedgerJSON: string(snap),
					})
				}
			}
		}
	}

	tools := []LoopTool{
		{
			Name:     "read",
			Info:     readInfo,
			ReadOnly: true,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				return runUnifiedRead(ctx, h, readTool, argsJSON)
			},
		},
		buildUnifiedEditTool(h, editTool, editInfo, cfg),
		buildActToolWithVault(effectiveHost.Workspace, cfg.VaultRoot),
		buildEvalTool(cfg),
		buildDelegateTool(h, cfg, readTool, readInfo),
		buildAskUserTool(cfg.AskUserHandler, onAskConfirmed),
	}

	return tools
}

func unifiedReadToolInfo(readTool *ReadTool) *schema.ToolInfo {
	if readTool == nil {
		readTool = &ReadTool{}
	}
	readInfo, _ := readTool.Info(context.Background())
	if readInfo != nil {
		readInfo.Desc = "Pure-URL read across AsterLab URIs: asterml://current/{raw|objects|graph|schedule|assess|outline}, obj://<id>, ledger://..., vault://..., vault://files, vault://file/<path>, vivarium://..., pantry://..., calendar://..., timer://..., run://..., krt://..., gallery://..., ui://..., cfg://..., reagent://..., help://{cards|actions|uris|edit}[/<topic>], skill://..., agent://..., scheme://index, source://search/{web|lit}?q=..., doi://, pmid://, pmc://, rrid://, pubchem://, mcp://, https://"
	}
	return readInfo
}

// isLegacyComputeAlias reports whether name is one of the 7 previously
// top-level scientific ACI tool names now converged under compute(action=...).
func isLegacyComputeAlias(name string) bool {
	switch strings.TrimSpace(name) {
	case "create_plate", "assign_samples",
		"prepare_solution", "serial_dilution", "calculate_seeding", "fit_standard_curve",
		"centrifuge", "group_mastermix", "reagent_budget", "aliquot_transfer",
		"analyze_readout":
		return true
	default:
		return false
	}
}

// injectComputeAction injects "action": action into a JSON arguments object if
// absent so legacy direct tool-name calls route cleanly through compute.
func injectComputeAction(action, argsJSON string) string {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" || trimmed == "{}" {
		b, _ := json.Marshal(map[string]string{"action": action})
		return string(b)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return argsJSON
	}
	if _, exists := obj["action"]; !exists {
		ab, _ := json.Marshal(action)
		obj["action"] = ab
		if out, err := json.Marshal(obj); err == nil {
			return string(out)
		}
	}
	return argsJSON
}

func extractComputeAction(argsJSON string) (string, error) {
	var probe struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &probe); err != nil {
		return "", codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend compute args as a JSON object with action")
	}
	act := strings.TrimSpace(probe.Action)
	if !isLegacyComputeAlias(act) {
		return "", codedErr("INVALID_ARGS", fmt.Sprintf("unsupported compute action %q", act), "set action to one of: create_plate, assign_samples, prepare_solution, serial_dilution, calculate_seeding, fit_standard_curve, centrifuge, group_mastermix, reagent_budget, aliquot_transfer, analyze_readout")
	}
	return act, nil
}

func computeToolInfo() *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: "compute",
		Desc: "Unified typed scientific computation & plate layout primitive. Dispatches by required 'action': (1) create_plate, (2) assign_samples, (3) prepare_solution (SC-11, Draft-first), (4) serial_dilution (SC-13, Draft-first), (5) calculate_seeding (SC-14, Draft-first), (6) fit_standard_curve (SC-25, Draft-first), (7) centrifuge (SC-15, Draft-first: rotor=f45|a462|fa45|a2mtp or r_mm, plus rcf OR rpm), (8) group_mastermix (SC-12, Draft-first: reaction_count/plate_id, reaction_vol_ul, overage_pct, components=[{name,stock,target,unit,role,exclude_from_mastermix}]), (9) reagent_budget (SC-17, Draft-first: items=[{name,required_qty,available_stock,unit,stock_unit,critical}]), (10) aliquot_transfer (SC-19, Draft-first: rows=[{source_id,stock_vol_ul,dead_vol_ul,aliquot_vol_ul,dest_ids}]), (11) analyze_readout (SC-24/26/28, read-only).",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"action":                       {Type: schema.String, Required: true, Desc: "create_plate | assign_samples | prepare_solution | serial_dilution | calculate_seeding | fit_standard_curve | centrifuge | group_mastermix | reagent_budget | aliquot_transfer | analyze_readout"},
			"draft_id":                     {Type: schema.String, Desc: "Optional existing draft ID for in-place revision (prepare_solution/serial_dilution/calculate_seeding)"},
			"title":                        {Type: schema.String, Desc: "Human-readable title"},
			"step_id":                      {Type: schema.String, Desc: "Optional enclosing step ID"},
			"commit":                       {Type: schema.Boolean, Desc: "Default false (Draft-first chat_draft); set true to commit calculator block to formal document"},
			"expected_hash":                {Type: schema.String, Desc: "Optional expected document SHA-256 hash"},
			"idempotency_key":              {Type: schema.String, Desc: "Optional idempotency key for mutating actions"},
			"plate_id":                     {Type: schema.String, Desc: "Target plate ID"},
			"format":                       {Type: schema.Integer, Desc: "create_plate: 4, 6, 12, 24, 48, 96, or 384"},
			"topology":                     {Type: schema.String, Desc: "create_plate: plate | dish | rack_1d | cohort"},
			"direction":                    {Type: schema.String, Desc: "create_plate: row | col"},
			"edge_blank":                   {Type: schema.Boolean, Desc: "create_plate: reserve perimeter wells as edge_pbs"},
			"sample_linkage":               {Type: schema.String, Desc: "shared_units | independent_units"},
			"groups":                       {Type: schema.Array, Desc: "create_plate: [{id, name, role, condition, independent_n, technical_repeats, wells_needed}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"group_id":                     {Type: schema.String, Desc: "assign_samples: existing group ID"},
			"group_ids":                    {Type: schema.Array, Desc: "Target group IDs subset", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
			"group_name":                   {Type: schema.String, Desc: "assign_samples: group name"},
			"group_role":                   {Type: schema.String, Desc: "assign_samples: control | treatment | vehicle | blank | comparator | reference"},
			"independent_n":                {Type: schema.Integer, Desc: "assign_samples: biological independent unit count"},
			"technical_repeats":            {Type: schema.Integer, Desc: "assign_samples: technical replicate count"},
			"wells":                        {Type: schema.Array, Desc: "assign_samples: well coordinates e.g. [\"B2\",\"B3\"]", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
			"explicit_wells":               {Type: schema.Array, Desc: "Explicit well subset", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
			"pinned_wells":                 {Type: schema.Array, Desc: "Wells pinned against auto-relayout", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
			"role":                         {Type: schema.String, Desc: "assign_samples well role: sample | blank | vehicle | positive_control | negative_control | standard | ntc | edge_pbs"},
			"sample_id":                    {Type: schema.String, Desc: "assign_samples: single sample ID"},
			"samples":                      {Type: schema.Object, Desc: "assign_samples: per-well sample_id map"},
			"replicates":                   {Type: schema.Object, Desc: "assign_samples: per-well replicate index map"},
			"factors":                      {Type: schema.Object, Desc: "assign_samples: orthogonal factor key-value strings"},
			"target_scope":                 {Type: schema.String, Desc: "cell_seeded_wells | all_occupied_wells | specific_groups | explicit_selection"},
			"mode":                         {Type: schema.String, Desc: "prepare_solution: ratio_dilution|c1v1|mass_conc|molarity; serial_dilution: minimal_waste|equal_volume_discard"},
			"stock_name":                   {Type: schema.String},
			"diluent_name":                 {Type: schema.String},
			"ratio_denom":                  {Type: schema.Number, Desc: "prepare_solution: N in 1:N dilution"},
			"volume_per_target_ul":         {Type: schema.Number, Desc: "prepare_solution: per-target volume in uL"},
			"target_count":                 {Type: schema.Integer, Desc: "prepare_solution: target well/sample count"},
			"overage_pct":                  {Type: schema.Number},
			"stock_conc":                   {Type: schema.Number},
			"stock_unit":                   {Type: schema.String},
			"target_conc":                  {Type: schema.Number},
			"target_unit":                  {Type: schema.String},
			"final_volume":                 {Type: schema.Number},
			"final_volume_unit":            {Type: schema.String},
			"mw":                           {Type: schema.Number, Desc: "Molecular weight (g/mol)"},
			"top_concentration":            {Type: schema.Number, Desc: "serial_dilution: highest concentration"},
			"concentration_unit":           {Type: schema.String, Desc: "serial_dilution: concentration unit"},
			"dilution_factor":              {Type: schema.Number, Desc: "Fold dilution factor"},
			"steps":                        {Type: schema.Integer, Desc: "serial_dilution: non-zero levels"},
			"volume_per_well_ul":           {Type: schema.Number, Desc: "Volume per single well in uL"},
			"replicates_per_concentration": {Type: schema.Integer, Desc: "serial_dilution: replicates per level"},
			"dead_volume_per_step_ul":      {Type: schema.Number, Desc: "serial_dilution: dead volume per step in uL"},
			"include_zero":                 {Type: schema.Boolean, Desc: "serial_dilution: include 0 vehicle blank"},
			"target_wells":                 {Type: schema.Array, ElemInfo: &schema.ParameterInfo{Type: schema.String}},
			"target_well_count":            {Type: schema.Integer, Desc: "calculate_seeding: target wells"},
			"target_cells_per_well":        {Type: schema.Number, Desc: "calculate_seeding: target cells/well"},
			"actual_stock_cells_per_ml":    {Type: schema.Number, Desc: "calculate_seeding: measured stock cells/mL"},
			"available_stock_volume_ul":    {Type: schema.Number},
			"square_counts":                {Type: schema.Array, Desc: "calculate_seeding: hemocytometer live counts", ElemInfo: &schema.ParameterInfo{Type: schema.Integer}},
			"dead_counts":                  {Type: schema.Array, Desc: "calculate_seeding: hemocytometer dead counts", ElemInfo: &schema.ParameterInfo{Type: schema.Integer}},
			"model":                        {Type: schema.String, Desc: "fit_standard_curve: ols | wls_1_x | wls_1_x2 | 4pl"},
			"conc_unit":                    {Type: schema.String},
			"signal_label":                 {Type: schema.String},
			"standards":                    {Type: schema.Array, Desc: "fit_standard_curve: [{conc, signal, excluded}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"unknowns":                     {Type: schema.Array, Desc: "fit_standard_curve: [{sample_id, signal, dilution_factor}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"kind":                         {Type: schema.String, Desc: "analyze_readout: cck8 | dose_response | qpcr | plate_heatmap"},
			"data_table_id":                {Type: schema.String},
			"value_column":                 {Type: schema.String},
			"control_group":                {Type: schema.String},
			"blank_mode":                   {Type: schema.String, Desc: "none | already_subtracted | group | fixed_value"},
			"blank_group":                  {Type: schema.String},
			"blank_value":                  {Type: schema.Number},
			"normalization_mode":           {Type: schema.String, Desc: "ratio_to_control | blank_subtracted_viability"},
			"target_gene":                  {Type: schema.String},
			"reference_gene":               {Type: schema.String},
			"calibrator_sample":            {Type: schema.String},
			"group":                        {Type: schema.String},
			"dose_unit":                    {Type: schema.String},
			"cells":                        {Type: schema.Array, Desc: "analyze_readout: [{plate_id, group, sample_id, gene, value, status}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"dose_points":                  {Type: schema.Array, Desc: "analyze_readout: [{dose, response, group, replicate, excluded}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"rotor":                        {Type: schema.String, Desc: "centrifuge preset: f45 | a462 | fa45 | a2mtp"},
			"r_mm":                         {Type: schema.Number, Desc: "centrifuge rotor radius (mm)"},
			"rpm":                          {Type: schema.Number, Desc: "centrifuge speed (RPM)"},
			"rcf":                          {Type: schema.Number, Desc: "centrifuge force (×g)"},
			"temp_c":                       {Type: schema.Number, Desc: "centrifuge temperature (°C)"},
			"duration_min":                 {Type: schema.Number, Desc: "centrifuge duration (min)"},
			"reaction_count":               {Type: schema.Integer, Desc: "group_mastermix reaction count"},
			"reaction_vol_ul":              {Type: schema.Number, Desc: "group_mastermix volume per reaction (uL)"},
			"components":                   {Type: schema.Array, Desc: "group_mastermix: [{name, stock, target, unit, stock_unit, role, exclude_from_mastermix}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"items":                        {Type: schema.Array, Desc: "reagent_budget: [{name, required_qty, available_stock, unit, stock_unit, critical}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
			"rows":                         {Type: schema.Array, Desc: "aliquot_transfer: [{source_id, stock_vol_ul, dead_vol_ul, aliquot_vol_ul, dest_ids}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object}},
		}),
	}
}

func buildUnifiedComputeTool(h *ScientificHarness) LoopTool {
	return LoopTool{
		Name:       "compute",
		Info:       computeToolInfo(),
		ReadOnly:   false,
		MutatesDoc: true,
		PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
			action, err := extractComputeAction(argsJSON)
			if err != nil {
				return nil, err
			}
			if h == nil || h.ACI == nil {
				return nil, codedErr("ACI_UNAVAILABLE", "ACI service is not initialized", "open a session via NewScientificHarness")
			}
			switch action {
			case "analyze_readout":
				var req aci.AnalyzeReadoutReq
				if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
					return nil, fmt.Errorf("[INVALID_ARGS] %w", err)
				}
				resp := h.ACI.AnalyzeReadout(ctx, req)
				if resp.DraftWidget != nil && h.ACIHooks != nil {
					h.ACIHooks.PublishDraftWidget(resp.DraftWidget)
				}
				out := resp.ToModelResult().CompactJSON()
				if !resp.OK && resp.Error != nil && resp.Status == aci.StatusError {
					return nil, fmt.Errorf("[%s] %s", resp.Error.Code, resp.Error.Message)
				}
				return &PendingWrite{ToolName: "compute", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: out}, nil

			case "prepare_solution", "serial_dilution", "calculate_seeding", "fit_standard_curve",
				"centrifuge", "group_mastermix", "reagent_budget", "aliquot_transfer":
				var probe struct {
					Commit bool `json:"commit"`
				}
				_ = json.Unmarshal([]byte(argsJSON), &probe)
				if !probe.Commit {
					// Draft-first path: run immediately in chat_draft mode without approval.
					resp, err := h.ACI.RunComputeAction(ctx, action, argsJSON)
					if err != nil {
						return nil, fmt.Errorf("[INVALID_ARGS] %w", err)
					}
					if resp.DraftWidget != nil && h.ACIHooks != nil {
						h.ACIHooks.PublishDraftWidget(resp.DraftWidget)
					}
					return &PendingWrite{ToolName: "compute", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: resp.ToModelResult().CompactJSON()}, nil
				}
				pe, err := h.ACI.PrepareAction(ctx, action, argsJSON)
				if err != nil {
					return nil, err
				}
				if pe.Blocked != nil {
					return &PendingWrite{ToolName: "compute", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: pe.Blocked.ToModelResult().CompactJSON()}, nil
				}
				return &PendingWrite{
					ToolName:       "compute",
					CallID:         callID,
					ArgsJSON:       argsJSON,
					URI:            pe.URI,
					ExpectedHash:   pe.ExpectedHash,
					IdempotencyKey: pe.IdempotencyKey,
					DiffPreview:    pe.DiffPreview,
					IsComputeDraft: true,
					IsACI:          true,
					SkipApproval:   h.ACI.AutoApproveEdit(),
				}, nil

			default: // create_plate, assign_samples
				pe, err := h.ACI.PrepareAction(ctx, action, argsJSON)
				if err != nil {
					return nil, err
				}
				if pe.Blocked != nil {
					return &PendingWrite{ToolName: "compute", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: pe.Blocked.ToModelResult().CompactJSON()}, nil
				}
				return &PendingWrite{
					ToolName:       "compute",
					CallID:         callID,
					ArgsJSON:       argsJSON,
					URI:            pe.URI,
					ExpectedHash:   pe.ExpectedHash,
					IdempotencyKey: pe.IdempotencyKey,
					DiffPreview:    pe.DiffPreview,
					OpsJSON:        pe.OpsJSON,
					IsACI:          true,
					SkipApproval:   h.ACI.AutoApproveEdit(),
				}, nil
			}
		},
		CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
			action, err := extractComputeAction(pw.ArgsJSON)
			if err != nil {
				return "", err
			}
			resp, err := h.ACI.CommitPreparedAction(ctx, &aci.PreparedEdit{
				Action:         action,
				URI:            pw.URI,
				ExpectedHash:   pw.ExpectedHash,
				IdempotencyKey: pw.IdempotencyKey,
				DiffPreview:    pw.DiffPreview,
				OpsJSON:        pw.OpsJSON,
				ArgsJSON:       pw.ArgsJSON,
				IsComputeDraft: pw.IsComputeDraft,
			})
			if err != nil {
				return "", err
			}
			if resp.DraftWidget != nil && h.ACIHooks != nil {
				h.ACIHooks.PublishDraftWidget(resp.DraftWidget)
			}
			return resp.ToModelResult().CompactJSON(), nil
		},
		DeclineWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			action, _ := extractComputeAction(pw.ArgsJSON)
			if action == "" {
				action = "compute"
			}
			return fmt.Sprintf(`{"ok":false,"status":"blocked","action":%q,"error":{"code":"DECLINED_BY_USER","message":"document write declined by user","hint":"no changes committed"}}`, action), nil
		},
	}
}

func runUnifiedRead(ctx context.Context, h *ScientificHarness, rt *ReadTool, argsJSON string) (string, error) {
	var req struct {
		URI     string `json:"uri"`
		Section string `json:"section"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
		Query   string `json:"query"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend read args as a JSON object with uri")
	}
	uri := strings.TrimSpace(req.URI)
	if uri == "" {
		return "", codedErr("INVALID_ARGS", "uri is required", `set uri, e.g. "asterml://current/outline"`)
	}

	// Unified URI: scheme://index or scheme://<name> -> SchemeRegistry introspection
	if strings.HasPrefix(uri, "scheme://") && h != nil && h.Schemes != nil {
		target := strings.Trim(strings.TrimPrefix(uri, "scheme://"), "/")
		if target == "" || target == "index" {
			return h.Schemes.SummaryJSON(), nil
		}
		sp, ok := h.Schemes.Resolve(target)
		if !ok {
			return "", codedErr("UNKNOWN_SCHEME", fmt.Sprintf("unknown scheme %q", target), `call read("scheme://index") to list registered URI schemes`)
		}
		b, _ := json.Marshal(sp)
		return string(b), nil
	}

	// Custom SchemeRegistry ReadHandler hook (OMP internal-urls symmetry).
	if h != nil && h.Schemes != nil {
		if sp, ok := h.Schemes.Resolve(uri); ok && sp.ReadHandler != nil {
			return sp.ReadHandler(ctx, uri, argsJSON)
		}
	}

	// Unified URI: asterml://current/outline -> aci.ObserveWorkspace
	if (uri == "asterml://current/outline" || strings.HasPrefix(uri, "asterml://current/outline?")) && h != nil && h.ACI != nil {
		includeRaw := strings.Contains(uri, "raw=true")
		return h.ACI.ObserveWorkspace(ctx, aci.ObserveWorkspaceReq{IncludeRaw: includeRaw}).ToModelResult().CompactJSON(), nil
	}

	// Unified URI: obj://<id> or obj://?q=... -> aci.InspectObject
	if strings.HasPrefix(uri, "obj://") && h != nil && h.ACI != nil {
		u, _ := url.Parse(uri)
		objID := strings.Trim(strings.TrimPrefix(strings.Split(uri, "?")[0], "obj://"), "/")
		q := req.Query
		if u != nil && u.Query().Get("q") != "" {
			q = u.Query().Get("q")
		}
		return h.ACI.InspectObject(ctx, aci.InspectObjectReq{ObjectID: objID, Query: q}).ToModelResult().CompactJSON(), nil
	}

	// Unified URI: capability://search?q=...&wave=...&component=... -> aci.DiscoverCapabilities
	if strings.HasPrefix(uri, "capability://") && h != nil && h.ACI != nil {
		u, _ := url.Parse(uri)
		capReq := aci.DiscoverCapabilitiesReq{Query: req.Query, TopK: 8}
		if u != nil {
			qv := u.Query()
			if v := qv.Get("q"); v != "" {
				capReq.Query = v
			}
			if v := qv.Get("wave"); v != "" {
				capReq.Wave = v
			}
			if v := qv.Get("component"); v != "" {
				capReq.Component = v
			}
			if v := qv.Get("top_k"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					capReq.TopK = n
				}
			}
		}
		return h.ACI.DiscoverCapabilities(ctx, capReq).ToModelResult().CompactJSON(), nil
	}

	// Unified URI: agent://<id> -> delegated subagent result store
	if strings.HasPrefix(uri, "agent://") {
		agentID := strings.Trim(strings.TrimPrefix(uri, "agent://"), "/")
		if h == nil || h.Agents == nil {
			return "", codedErr("AGENT_STORE_UNAVAILABLE", "no delegated subagent outputs stored", "call delegate first")
		}
		if agentID == "" || agentID == "index" {
			b, _ := json.Marshal(map[string]any{"agents": h.Agents.ListIDs()})
			return string(b), nil
		}
		out, ok := h.Agents.Get(agentID)
		if !ok {
			return "", codedErr("UNKNOWN_AGENT", fmt.Sprintf("unknown agent id %q", agentID), "read agent://index to list available runs")
		}
		return out, nil
	}

	return rt.InvokableRun(ctx, argsJSON)
}

func unifiedEditToolInfo() *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: "edit",
		Desc: `Atomic edit for .md scientific notebooks (approval-gated) or ledger://current. Prefer edits:[{old_text,new_text,all?}] (old_text:"" appends), old_text/new_text shorthand, or hashline patch (PUT/CUT). See read("help://edit").`,
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri": {Type: schema.String, Desc: `Default "asterml://current"; also vault://<path>, ledger://current`},
			"edits": {
				Type: schema.Array,
				Desc: `Replace list [{old_text,new_text,all?}]; old_text:"" appends`,
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"old_text": {Type: schema.String},
						"new_text": {Type: schema.String},
						"all":      {Type: schema.Boolean},
					},
				},
			},
			"old_text":      {Type: schema.String, Desc: "Single-edit text to replace (empty appends)"},
			"new_text":      {Type: schema.String, Desc: "Single-edit replacement/appended text"},
			"patch":         {Type: schema.String, Desc: "Hashline patch (PUT N.=M:, PUT <N:, PUT >N:, PUT >$:, CUT N.=M)"},
			"expected_hash": {Type: schema.String, Desc: "Optional expected SHA-256"},
			"ops": {
				Type:     schema.Array,
				Desc:     "Optional ledger:// or legacy astercmd ops",
				ElemInfo: &schema.ParameterInfo{Type: schema.Object},
			},
		}),
	}
}

func buildUnifiedEditTool(h *ScientificHarness, et *EditTool, info *schema.ToolInfo, cfg HarnessConfig) LoopTool {
	return LoopTool{
		Name:       "edit",
		Info:       info,
		ReadOnly:   false,
		MutatesDoc: true,
		PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
			var probe struct {
				Action   string       `json:"action"`
				URI      string       `json:"uri"`
				Kind     string       `json:"kind"`
				ModuleID string       `json:"module_id"`
				Ops      []editOpJSON `json:"ops"`
			}
			if err := json.Unmarshal([]byte(argsJSON), &probe); err != nil {
				return nil, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend edit args as valid JSON")
			}

			// 0. Symmetric SchemeRegistry dispatch & write-tier enforcement.
			if h != nil && h.Schemes != nil && probe.URI != "" {
				if sp, ok := h.Schemes.Resolve(probe.URI); ok {
					if sp.WriteTier == WriteTierReadOnly {
						return nil, codedErr("READ_ONLY_SCHEME", fmt.Sprintf("scheme %q is read-only", sp.Scheme), `inspect read("scheme://index") for writable schemes`)
					}
					if sp.EditPrepare != nil {
						unlock := h.Schemes.LockRewrite(probe.URI)
						defer unlock()
						return sp.EditPrepare(ctx, callID, probe.URI, argsJSON)
					}
					if (sp.Backing == "workspace" || sp.Backing == "ui") && h.effectiveHost != nil && h.effectiveHost.Workspace != nil {
						if mut, ok := h.effectiveHost.Workspace.(host.WorkspaceMutateHost); ok {
							unlock := h.Schemes.LockRewrite(probe.URI)
							defer unlock()
							preview, autoOK, err := mut.PrepareWorkspaceEdit(probe.URI, argsJSON)
							if err != nil {
								return nil, err
							}
							if autoOK || sp.WriteTier == WriteTierAuto {
								out, cerr := mut.CommitWorkspaceEdit(probe.URI, argsJSON)
								if cerr != nil {
									return nil, cerr
								}
								return &PendingWrite{ToolName: "edit", CallID: callID, ArgsJSON: argsJSON, URI: probe.URI, BlockedOutput: out}, nil
							}
							return &PendingWrite{
								ToolName:    "edit",
								CallID:      callID,
								ArgsJSON:    argsJSON,
								URI:         probe.URI,
								DiffPreview: preview,
							}, nil
						}
					}
				}
			}

			// 1. Ledger edits execute immediately (do not touch the formal .md note).
			if strings.HasPrefix(probe.URI, "ledger://") || probe.Action == "ledger" {
				if len(probe.Ops) == 0 {
					return nil, codedErr("INVALID_ARGS", "non-empty ops are required for ledger edit", "provide ledger.upsert, ledger.resolve, or ledger.remove ops")
				}
				ops := make([]tx.EditOp, len(probe.Ops))
				for i, o := range probe.Ops {
					ops[i] = o.toEditOp()
				}
				uri := probe.URI
				if uri == "" {
					uri = "ledger://current"
				}
				out, err := et.runLedgerEdit(argsJSON, time.Now(), uri, ops)
				if err != nil {
					return nil, err
				}
				if h != nil && h.Bus != nil {
					sid, tid := h.telemetry.activeTurn()
					h.Bus.Publish(control.HarnessEvent{
						Kind:       control.EventLedgerUpdated,
						SessionID:  sid,
						TurnID:     tid,
						ToolName:   "edit",
						LedgerJSON: out,
					})
				}
				return &PendingWrite{ToolName: "edit", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: out}, nil
			}

			// 2. OMP Replace + Hashline Patch route for asterml:// and vault:// documents.
			ompReq, isOMP, ompErr := isOMPEditRequest(argsJSON)
			if ompErr != nil {
				if strings.HasPrefix(strings.TrimSpace(ompErr.Error()), "[") {
					return nil, ompErr
				}
				return nil, codedErr("INVALID_ARGS", "invalid OMP edit arguments: "+ompErr.Error(), `use edits:[{old_text,new_text,all?}], edits:[{append:"..."}], old_text/new_text, or patch; see read("help://edit")`)
			}
			if isOMP {
				uri := strings.TrimSpace(ompReq.URI)
				if uri == "" {
					uri = "asterml://current"
					ompReq.URI = uri
				}
				if h != nil && h.Schemes != nil {
					unlock := h.Schemes.LockRewrite(uri)
					defer unlock()
				}
				return prepareOMPEdit(et, callID, argsJSON, ompReq, cfg)
			}

			// 3. Legacy ACI component insert / update route (backward compatible).
			act := strings.ToLower(strings.TrimSpace(probe.Action))
			if act == "" {
				if probe.Kind != "" && len(probe.Ops) == 0 {
					act = "insert"
				} else if probe.ModuleID != "" && len(probe.Ops) == 0 {
					act = "update"
				}
			}
			if (act == "insert" || act == "update") && h != nil && h.ACI != nil {
				aciAction := "insert_component"
				if act == "update" {
					aciAction = "update_component"
				}
				pe, err := h.ACI.PrepareAction(ctx, aciAction, argsJSON)
				if err != nil {
					return nil, err
				}
				if pe.Blocked != nil {
					return &PendingWrite{ToolName: "edit", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: pe.Blocked.ToModelResult().CompactJSON()}, nil
				}
				return &PendingWrite{
					ToolName:       "edit",
					CallID:         callID,
					ArgsJSON:       argsJSON,
					URI:            pe.URI,
					ExpectedHash:   pe.ExpectedHash,
					IdempotencyKey: pe.IdempotencyKey,
					DiffPreview:    pe.DiffPreview,
					OpsJSON:        pe.OpsJSON,
					IsACI:          true,
					SkipApproval:   h.ACI.AutoApproveEdit(),
				}, nil
			}

			// 4. Legacy raw hybrid / astercmd ops route.
			if h != nil && h.Schemes != nil {
				unlock := h.Schemes.LockRewrite(probe.URI)
				defer unlock()
			}
			return prepareRawEdit(et, callID, argsJSON, cfg)
		},
		CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
			if h != nil && h.Schemes != nil && pw.URI != "" {
				if sp, ok := h.Schemes.Resolve(pw.URI); ok {
					unlock := h.Schemes.LockRewrite(pw.URI)
					defer unlock()
					if sp.EditCommit != nil {
						return sp.EditCommit(ctx, pw)
					}
					if (sp.Backing == "workspace" || sp.Backing == "ui") && h.effectiveHost != nil && h.effectiveHost.Workspace != nil {
						if mut, ok := h.effectiveHost.Workspace.(host.WorkspaceMutateHost); ok {
							return mut.CommitWorkspaceEdit(pw.URI, pw.ArgsJSON)
						}
					}
				}
			}
			if pw.IsACI && h != nil && h.ACI != nil {
				resp, err := h.ACI.CommitPreparedAction(ctx, &aci.PreparedEdit{
					Action:         pw.ToolName,
					URI:            pw.URI,
					ExpectedHash:   pw.ExpectedHash,
					IdempotencyKey: pw.IdempotencyKey,
					DiffPreview:    pw.DiffPreview,
					OpsJSON:        pw.OpsJSON,
					ArgsJSON:       pw.ArgsJSON,
				})
				if err != nil {
					return "", err
				}
				return resp.ToModelResult().CompactJSON(), nil
			}
			if isOMPPending(pw) {
				return commitOMPEdit(et, pw, cfg)
			}
			return commitRawEdit(et, pw)
		},
		DeclineWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			uri := ""
			if pw != nil {
				uri = pw.URI
			}
			b, _ := json.Marshal(map[string]any{
				"ok":     false,
				"status": "blocked",
				"uri":    uri,
				"error": map[string]any{
					"code":    "DECLINED_BY_USER",
					"message": "edit declined by user",
					"hint":    "no changes committed; revise or ask user for guidance before retrying",
				},
			})
			return string(b), nil
		},
	}
}

func prepareRawEdit(et *EditTool, callID, argsJSON string, cfg HarnessConfig) (*PendingWrite, error) {
	var req struct {
		URI            string       `json:"uri"`
		ExpectedHash   string       `json:"expected_hash"`
		IdempotencyKey string       `json:"idempotency_key"`
		Ops            []editOpJSON `json:"ops"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return nil, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend edit args as a JSON object with uri, expected_hash, idempotency_key, ops")
	}
	if req.URI == "" || req.ExpectedHash == "" || req.IdempotencyKey == "" || len(req.Ops) == 0 {
		return nil, codedErr("INVALID_ARGS", "uri, expected_hash, idempotency_key and non-empty ops are required", "declare all required fields; see edit tool schema")
	}
	ops := make([]tx.EditOp, len(req.Ops))
	for i, o := range req.Ops {
		ops[i] = o.toEditOp()
	}
	var diff string
	if et.Docs != nil {
		if et.Docs.Dirty() {
			return nil, tx.ErrUnsavedDraft
		}
		if _, err := et.Docs.RefreshContext(); err != nil {
			return nil, err
		}
		if tx.NormalizeHash(et.Docs.DiskHash()) != tx.NormalizeHash(req.ExpectedHash) {
			return nil, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read the document and retry with its current hash", tx.ErrConflict, safeShort(et.Docs.DiskHash()), safeShort(req.ExpectedHash))
		}
		var err error
		diff, err = et.Docs.PreviewEdit(req.ExpectedHash, ops)
		if err != nil {
			if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
				return nil, err
			}
			return nil, codedErr("EDIT_FAILED", err.Error(), "check command_id/args or anchor/target_block_id values, then re-read the document")
		}
	} else {
		if et.Doc == nil || et.Gate == nil {
			return nil, codedErr("EDIT_UNAVAILABLE", "no active document/gate", "open a session with a document before editing")
		}
		if et.Gate.ModeLab && et.Gate.ApplyFn == nil {
			return nil, tx.ErrModeLabShield
		}
		if et.Doc.Dirty {
			return nil, tx.ErrUnsavedDraft
		}
		if _, err := et.Doc.RefreshContext(); err != nil {
			return nil, err
		}
		if tx.NormalizeHash(et.Doc.DiskHash) != tx.NormalizeHash(req.ExpectedHash) {
			return nil, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read the document and retry with its current hash", tx.ErrConflict, safeShort(et.Doc.DiskHash), safeShort(req.ExpectedHash))
		}
		var nextSrc string
		var err error
		if et.Gate.ApplyFn != nil {
			nextSrc, err = et.Gate.ApplyFn(et.Doc.Buffer, ops, et.Gate.ModeLab)
		} else {
			nextSrc, err = tx.ApplyHybridEdit(et.Doc.Buffer, ops)
		}
		if err != nil {
			if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
				return nil, err
			}
			return nil, codedErr("EDIT_FAILED", err.Error(), "check command_id/args or anchor/target_block_id values, then re-read the document")
		}
		diff = tx.UnifiedDiff(et.Doc.Buffer, nextSrc, et.Doc.Path)
	}
	opsJSON, _ := json.Marshal(ops)
	return &PendingWrite{
		ToolName:       "edit",
		CallID:         callID,
		ArgsJSON:       argsJSON,
		URI:            req.URI,
		ExpectedHash:   req.ExpectedHash,
		IdempotencyKey: req.IdempotencyKey,
		DiffPreview:    diff,
		OpsJSON:        opsJSON,
		SkipApproval:   cfg.AutoApproveEdit && !cfg.AlwaysAskEdit,
	}, nil
}

func commitRawEdit(et *EditTool, pw *PendingWrite) (string, error) {
	var ops []tx.EditOp
	if err := json.Unmarshal(pw.OpsJSON, &ops); err != nil {
		return "", fmt.Errorf("decode edit ops: %w", err)
	}
	if et.Docs != nil {
		res, err := et.Docs.CommitEdit(pw.ExpectedHash, pw.IdempotencyKey, ops)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(res)
		return string(b), nil
	}
	prevApprove := et.Gate.ApproveFn
	et.Gate.ApproveFn = func(string) bool { return true }
	res, err := et.Gate.ExecuteEdit(et.Doc, pw.ExpectedHash, pw.IdempotencyKey, ops)
	et.Gate.ApproveFn = prevApprove
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(res)
	return string(b), nil
}

// DelegateOutput is the structured JSON yield returned by the delegate subagent.
type DelegateOutput struct {
	AgentID       string   `json:"agent_id"`
	Summary       string   `json:"summary"`
	Findings      []string `json:"findings,omitempty"`
	Citations     []string `json:"citations,omitempty"`
	InputTokens   int      `json:"input_tokens"`
	OutputTokens  int      `json:"output_tokens"`
	ToolStepsUsed int      `json:"tool_steps_used"`
	URI           string   `json:"uri"`
}

func buildDelegateTool(h *ScientificHarness, cfg HarnessConfig, rt *ReadTool, readInfo *schema.ToolInfo) LoopTool {
	info := &schema.ToolInfo{
		Name: "delegate",
		Desc: "Spawn an isolated read-only subagent (reusing the unified agent loop with child budget and read-only tools) to research literature, audit documents, or verify evidence without polluting the main conversation window. Returns structured JSON persisted at agent://<id>.",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"task":      {Type: schema.String, Required: true, Desc: "Focused read-only research/audit task"},
			"max_steps": {Type: schema.Integer, Desc: "Optional child tool step budget (default 6, max 12)"},
		}),
	}
	return LoopTool{
		Name:     "delegate",
		Info:     info,
		ReadOnly: true,
		Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
			var req struct {
				Task     string `json:"task"`
				MaxSteps int    `json:"max_steps"`
			}
			if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
				return "", codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `pass {"task":"..."}`)
			}
			if strings.TrimSpace(req.Task) == "" {
				return "", codedErr("INVALID_ARGS", "task is required", `pass {"task":"..."}`)
			}
			maxSteps := req.MaxSteps
			if maxSteps <= 0 {
				maxSteps = 6
			}
			if maxSteps > 12 {
				maxSteps = 12
			}
			parentSID, parentTID := h.telemetry.activeTurn()
			if parentSID == "" {
				parentSID = cfg.SessionID
			}
			res, err := RunDelegateSubagent(ctx, DelegateConfig{
				VaultRoot:       cfg.VaultRoot,
				ParentSessionID: parentSID,
				ParentTurnID:    parentTID,
				Model:           cfg.Model,
				ModelProfile:    cfg.ModelProfile,
				Router:          cfg.Router,
				Skills:          h.Skills,
				MCP:             h.MCP,
				ReadTool:        rt,
				ReadInfo:        readInfo,
				Schemes:         h.Schemes,
				ACI:             h.ACI,
				Agents:          h.Agents,
				Bus:             h.Bus,
				Trace:           h.Trace,
				MaxToolSteps:    maxSteps,
				Query:           req.Task,
				TaskTitle:       truncateRunes(strings.TrimSpace(req.Task), 80),
				RegisterCancel:  h.registerSubagentCancel,
			})
			if err != nil {
				return "", err
			}
			b, _ := json.Marshal(res)
			return string(b), nil
		},
	}
}

// DelegateConfig configures an isolated read-only subagent running on runLoop.
type DelegateConfig struct {
	VaultRoot       string
	SessionsDir     string
	ParentSessionID string
	ParentTurnID    string
	TaskTitle       string
	Model           einomodel.ToolCallingChatModel
	ModelProfile    *modelpkg.ModelProfile
	Router          *source.Router
	Skills          *skills.Registry
	MCP             *mcp.Registry
	ReadTool        *ReadTool
	ReadInfo        *schema.ToolInfo
	Schemes         *SchemeRegistry
	ACI             *aci.Service
	Agents          *AgentStore
	Bus             *control.EventBus
	Trace           *tx.TraceLogger
	MaxToolSteps    int
	Query           string
	// RegisterCancel optionally registers the per-subagent cancel function so
	// callers (e.g. Session.CancelSubagent) can abort a specific subagent.
	RegisterCancel func(agentID string, cancel context.CancelFunc) (unregister func())
}

// RunDelegateSubagent executes an isolated read-only subagent using the exact
// same runLoop engine with inherited child budget, live streaming progress
// events, per-subagent cancellation, JSONL transcript persistence, EventBus
// parent/child attribution, TraceLogger logging, and structured JSON yield.
func RunDelegateSubagent(ctx context.Context, cfg DelegateConfig) (*DelegateOutput, error) {
	if cfg.Model == nil {
		return nil, fmt.Errorf("delegate subagent requires a model")
	}
	agentID := fmt.Sprintf("sub-%d", loopCallSeq.Add(1))
	maxSteps := cfg.MaxToolSteps
	if maxSteps <= 0 {
		maxSteps = 6
	}
	taskTitle := strings.TrimSpace(cfg.TaskTitle)
	if taskTitle == "" {
		taskTitle = truncateRunes(strings.TrimSpace(cfg.Query), 80)
	}
	startedAt := time.Now()
	elapsedMs := func() int64 {
		ms := time.Since(startedAt).Milliseconds()
		if ms < 0 {
			return 0
		}
		return ms
	}

	subCtx, subCancel := context.WithCancel(ctx)
	defer subCancel()
	if cfg.RegisterCancel != nil {
		unregister := cfg.RegisterCancel(agentID, subCancel)
		if unregister != nil {
			defer unregister()
		}
	}

	sessionsBase := strings.TrimSpace(cfg.SessionsDir)
	if sessionsBase == "" && strings.TrimSpace(cfg.VaultRoot) != "" {
		sessionsBase = filepath.Join(cfg.VaultRoot, ".asterlab", "sessions")
	}
	transcript := newSubagentTranscriptWriter(sessionsBase, cfg.ParentSessionID, agentID)
	defer transcript.Close()

	childBudget := control.NewBudgetGuard(control.BudgetConfig{
		MaxToolSteps:     maxSteps,
		MaxSessionTokens: 0,
		WarnRatio:        0.8,
	})
	childDoom := control.NewDoomLoopGuard(2)
	rt := cfg.ReadTool
	if rt == nil {
		rt = &ReadTool{Router: cfg.Router, Skills: cfg.Skills, MCP: cfg.MCP, SpillMaxByte: 12 * 1024}
	}
	readInfo := cfg.ReadInfo
	if readInfo == nil {
		readInfo = unifiedReadToolInfo(rt)
	}
	schemes := cfg.Schemes
	if schemes == nil {
		schemes = NewDefaultSchemeRegistry()
	}
	subTools := []LoopTool{
		{
			Name:     "read",
			Info:     readInfo,
			ReadOnly: true,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				return runUnifiedRead(ctx, &ScientificHarness{ACI: cfg.ACI, Agents: cfg.Agents, Schemes: schemes}, rt, argsJSON)
			},
		},
	}

	publishProgress := func(ev control.HarnessEvent) {
		ev.Kind = control.EventSubagentProgress
		ev.SessionID = cfg.ParentSessionID
		ev.ParentTurnID = cfg.ParentTurnID
		ev.AgentID = agentID
		ev.TaskTitle = taskTitle
		if ev.ElapsedMs == 0 {
			ev.ElapsedMs = elapsedMs()
		}
		if cfg.Bus != nil {
			cfg.Bus.Publish(ev)
		}
	}

	publishProgress(control.HarnessEvent{
		StepLabel: "starting",
		Text:      "started: " + cfg.Query,
	})
	transcript.Write(SubagentTraceEvent{
		Kind:         "started",
		AgentID:      agentID,
		ParentTurnID: cfg.ParentTurnID,
		TaskTitle:    taskTitle,
		StepLabel:    "starting",
		Text:         cfg.Query,
		ElapsedMs:    0,
	})

	subBus := control.NewEventBus()
	subCh, subUnsub := subBus.Subscribe(128)
	var bridgeWG sync.WaitGroup
	bridgeWG.Add(1)
	go func() {
		defer bridgeWG.Done()
		steps := 0
		for ev := range subCh {
			el := elapsedMs()
			switch ev.Kind {
			case control.EventThinkingDelta:
				if ev.Text == "" {
					continue
				}
				publishProgress(control.HarnessEvent{
					StepLabel:      "thinking",
					ToolStepsUsed:  steps,
					ElapsedMs:      el,
					DeltaReasoning: ev.Text,
				})
				transcript.Write(SubagentTraceEvent{
					Kind:          "thinking",
					AgentID:       agentID,
					ParentTurnID:  cfg.ParentTurnID,
					TaskTitle:     taskTitle,
					StepLabel:     "thinking",
					ToolStepsUsed: steps,
					Reasoning:     ev.Text,
					ElapsedMs:     el,
				})
			case control.EventTextDelta:
				if ev.Text == "" {
					continue
				}
				publishProgress(control.HarnessEvent{
					StepLabel:     "responding",
					ToolStepsUsed: steps,
					ElapsedMs:     el,
					DeltaText:     ev.Text,
				})
				transcript.Write(SubagentTraceEvent{
					Kind:          "text",
					AgentID:       agentID,
					ParentTurnID:  cfg.ParentTurnID,
					TaskTitle:     taskTitle,
					StepLabel:     "responding",
					ToolStepsUsed: steps,
					Text:          ev.Text,
					ElapsedMs:     el,
				})
			case control.EventToolStarted:
				lbl := "tool:" + ev.ToolName
				publishProgress(control.HarnessEvent{
					StepLabel:     lbl,
					ToolName:      ev.ToolName,
					ToolArgsJSON:  ev.ToolArgsJSON,
					ToolStepsUsed: steps,
					ElapsedMs:     el,
				})
				transcript.Write(SubagentTraceEvent{
					Kind:          "tool_started",
					AgentID:       agentID,
					ParentTurnID:  cfg.ParentTurnID,
					TaskTitle:     taskTitle,
					StepLabel:     lbl,
					ToolName:      ev.ToolName,
					ToolArgsJSON:  ev.ToolArgsJSON,
					ToolStepsUsed: steps,
					ElapsedMs:     el,
				})
			case control.EventToolResult:
				steps++
				lbl := "tool_done:" + ev.ToolName
				publishProgress(control.HarnessEvent{
					StepLabel:     lbl,
					ToolName:      ev.ToolName,
					ToolArgsJSON:  ev.ToolArgsJSON,
					ToolOutput:    ev.ToolOutput,
					ToolStepsUsed: steps,
					ElapsedMs:     el,
					IsError:       ev.IsError,
					Error:         ev.Error,
				})
				transcript.Write(SubagentTraceEvent{
					Kind:          "tool_result",
					AgentID:       agentID,
					ParentTurnID:  cfg.ParentTurnID,
					TaskTitle:     taskTitle,
					StepLabel:     lbl,
					ToolName:      ev.ToolName,
					ToolArgsJSON:  ev.ToolArgsJSON,
					ToolOutput:    ev.ToolOutput,
					ToolStepsUsed: steps,
					ElapsedMs:     el,
					IsError:       ev.IsError,
					Error:         ev.Error,
				})
			}
		}
	}()

	out, err := runLoop(subCtx, LoopConfig{
		SessionID:       cfg.ParentSessionID,
		TurnID:          agentID,
		ParentTurnID:    cfg.ParentTurnID,
		AgentID:         agentID,
		Model:           cfg.Model,
		ModelProfile:    cfg.ModelProfile,
		Instruction:     "Read-only research/audit subagent. Use read to verify evidence with verbatim quotes. Never fabricate citations or numbers. Respond concisely with JSON {\"summary\":\"...\",\"findings\":[...],\"citations\":[...]} when possible.",
		Tools:           subTools,
		EnableStreaming: true,
		MaxIterations:   maxSteps + 2,
		Bus:             subBus,
		Doom:            childDoom,
		Budget:          childBudget,
		Trace:           cfg.Trace,
	}, []*schema.Message{schema.UserMessage(cfg.Query)}, nil, nil, startedAt)

	subBus.Close()
	bridgeWG.Wait()
	subUnsub()

	finalElapsed := elapsedMs()
	finalSteps := childBudget.Stats().ToolSteps
	inTok, outTok := 0, 0
	if out != nil {
		inTok = out.InputTokens
		outTok = out.OutputTokens
	}

	if err != nil {
		cancelled := subCtx.Err() == context.Canceled || ctx.Err() == context.Canceled || strings.Contains(err.Error(), context.Canceled.Error())
		if cancelled {
			publishProgress(control.HarnessEvent{
				StepLabel:     "cancelled",
				ToolStepsUsed: finalSteps,
				InputTokens:   inTok,
				OutputTokens:  outTok,
				ElapsedMs:     finalElapsed,
				Text:          "cancelled",
				Error:         err.Error(),
				Done:          true,
				Cancelled:     true,
			})
			transcript.Write(SubagentTraceEvent{
				Kind:          "cancelled",
				AgentID:       agentID,
				ParentTurnID:  cfg.ParentTurnID,
				TaskTitle:     taskTitle,
				StepLabel:     "cancelled",
				ToolStepsUsed: finalSteps,
				InputTokens:   inTok,
				OutputTokens:  outTok,
				ElapsedMs:     finalElapsed,
				Error:         err.Error(),
				Done:          true,
				Cancelled:     true,
			})
			return nil, err
		}
		publishProgress(control.HarnessEvent{
			StepLabel:     "error",
			ToolStepsUsed: finalSteps,
			InputTokens:   inTok,
			OutputTokens:  outTok,
			ElapsedMs:     finalElapsed,
			IsError:       true,
			Error:         err.Error(),
			Text:          err.Error(),
			Done:          true,
		})
		transcript.Write(SubagentTraceEvent{
			Kind:          "error",
			AgentID:       agentID,
			ParentTurnID:  cfg.ParentTurnID,
			TaskTitle:     taskTitle,
			StepLabel:     "error",
			ToolStepsUsed: finalSteps,
			InputTokens:   inTok,
			OutputTokens:  outTok,
			ElapsedMs:     finalElapsed,
			IsError:       true,
			Error:         err.Error(),
			Done:          true,
		})
		return nil, err
	}
	if strings.TrimSpace(out.Text) == "" {
		emptyErr := fmt.Errorf("research sub-context produced empty output")
		publishProgress(control.HarnessEvent{
			StepLabel:     "error",
			ToolStepsUsed: finalSteps,
			InputTokens:   inTok,
			OutputTokens:  outTok,
			ElapsedMs:     finalElapsed,
			IsError:       true,
			Error:         emptyErr.Error(),
			Text:          emptyErr.Error(),
			Done:          true,
		})
		transcript.Write(SubagentTraceEvent{
			Kind:          "error",
			AgentID:       agentID,
			ParentTurnID:  cfg.ParentTurnID,
			TaskTitle:     taskTitle,
			StepLabel:     "error",
			ToolStepsUsed: finalSteps,
			InputTokens:   inTok,
			OutputTokens:  outTok,
			ElapsedMs:     finalElapsed,
			IsError:       true,
			Error:         emptyErr.Error(),
			Done:          true,
		})
		return nil, emptyErr
	}

	result := &DelegateOutput{
		AgentID:       agentID,
		Summary:       strings.TrimSpace(out.Text),
		InputTokens:   inTok,
		OutputTokens:  outTok,
		ToolStepsUsed: finalSteps,
		URI:           "agent://" + agentID,
	}
	// If the subagent yielded structured JSON, promote its fields cleanly.
	var parsed struct {
		Summary   string   `json:"summary"`
		Findings  []string `json:"findings"`
		Citations []string `json:"citations"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(out.Text)), &parsed) == nil && parsed.Summary != "" {
		result.Summary = parsed.Summary
		result.Findings = parsed.Findings
		result.Citations = parsed.Citations
	}

	if cfg.Agents != nil {
		b, _ := json.Marshal(result)
		cfg.Agents.Put(agentID, string(b))
	}
	transcript.Write(SubagentTraceEvent{
		Kind:          "completed",
		AgentID:       agentID,
		ParentTurnID:  cfg.ParentTurnID,
		TaskTitle:     taskTitle,
		StepLabel:     "completed",
		ToolStepsUsed: result.ToolStepsUsed,
		InputTokens:   result.InputTokens,
		OutputTokens:  result.OutputTokens,
		ElapsedMs:     finalElapsed,
		Text:          result.Summary,
		Done:          true,
	})
	publishProgress(control.HarnessEvent{
		StepLabel:     "completed",
		ToolStepsUsed: result.ToolStepsUsed,
		InputTokens:   result.InputTokens,
		OutputTokens:  result.OutputTokens,
		ElapsedMs:     finalElapsed,
		Text:          "completed",
		Done:          true,
	})
	return result, nil
}
