package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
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

// buildUnifiedTools constructs the converged 11-tool orthogonal scientific
// tool surface (legacy raw calc is isolated strictly in ACILegacy mode):
//
//  1. read               (unified URI namespace: asterml/obj/scene/viz/ledger/skill/source/capability/agent/cmd/calendar/pantry/vivarium/timer/vault/doi/pmid/pmc/mcp/rrid/pubchem/https)
//  2. edit               (unified atomic doc edit: ops, ledger://current, insert, update -> single HarnessGate + post-write SciGraph diagnostics)
//  3. viz                (declarative scene IR)
//  4. create_plate       (SC-01/07)
//  5. assign_samples     (SC-01/07)
//  6. prepare_solution   (SC-11, Draft-first)
//  7. serial_dilution    (SC-13, Draft-first)
//  8. calculate_seeding  (SC-14, Draft-first)
//  9. fit_standard_curve (SC-25, Draft-first)
// 10. analyze_readout    (SC-24/26/28)
// 11. delegate           (first-class read-only subagent reusing runLoop)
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
		SpillMaxByte:    16384,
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
	vizTool := h.Viz
	if vizTool != nil {
		vizTool.Telemetry = nil
	}

	readInfo, _ := readTool.Info(context.Background())
	if readInfo != nil {
		readInfo.Desc = "Unified read over ALL AsterLab URIs and scientific workspace discovery: asterml://current/{raw|objects|graph|schedule|assess|outline}, obj://<id|?q=...>, scene://<id>, viz://<id>, ledger://{current|open_questions|decisions|evidence|constraints|facts}, capability://search?q=...&wave=...&component=..., agent://<id>, skill://{index|<name>}, source://search/{web|lit}?q=..., doi://<doi>, pmid://<pmid>, pmc://<pmcid>, vault://{relpath|index}, cmd://{list|describe/<id>}, calendar://..., pantry://..., vivarium://..., timer://active, mcp://..., rrid://..., pubchem://..., https://..."
	}

	vizInfo, _ := vizTool.Info(context.Background())
	editInfo := unifiedEditToolInfo()

	// Helper to read catalog descriptions cleanly from pkg/aci.
	descByName := map[string]string{}
	for _, entry := range aci.ToolCatalog() {
		descByName[entry.ToolName] = entry.Description
	}

	// Build Eino ToolInfo map for ACI tools by reusing aci.BuildTools schemas.
	aciInfo := map[string]*schema.ToolInfo{}
	for _, bt := range aci.BuildTools(h.ACI, nil) {
		if info, err := bt.Info(context.Background()); err == nil && info != nil {
			aciInfo[info.Name] = info
		}
	}

	makeACIReadTool := func(name string, run func(ctx context.Context, argsJSON string) (aci.Response, error)) LoopTool {
		return LoopTool{
			Name:     name,
			Info:     aciInfo[name],
			ReadOnly: true,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				resp, err := run(ctx, argsJSON)
				if err != nil {
					return "", fmt.Errorf("[INVALID_ARGS] %w", err)
				}
				if resp.DraftWidget != nil && h.ACIHooks != nil && h.ACI != nil {
					h.ACIHooks.PublishDraftWidget(resp.DraftWidget)
				}
				out := resp.ToModelResult().CompactJSON()
				if !resp.OK && resp.Error != nil && resp.Status == aci.StatusError {
					return out, fmt.Errorf("[%s] %s", resp.Error.Code, resp.Error.Message)
				}
				return out, nil
			},
		}
	}

	makeACIComputeTool := func(name string) LoopTool {
		return LoopTool{
			Name:       name,
			Info:       aciInfo[name],
			ReadOnly:   false,
			MutatesDoc: true,
			PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
				var probe struct {
					Commit bool `json:"commit"`
				}
				_ = json.Unmarshal([]byte(argsJSON), &probe)
				if !probe.Commit {
					// Draft-first path: run immediately in chat_draft mode without approval.
					resp, err := h.ACI.RunComputeAction(ctx, name, argsJSON)
					if err != nil {
						return nil, fmt.Errorf("[INVALID_ARGS] %w", err)
					}
					if resp.DraftWidget != nil && h.ACIHooks != nil {
						h.ACIHooks.PublishDraftWidget(resp.DraftWidget)
					}
					return &PendingWrite{ToolName: name, CallID: callID, ArgsJSON: argsJSON, BlockedOutput: resp.ToModelResult().CompactJSON()}, nil
				}
				pe, err := h.ACI.PrepareAction(ctx, name, argsJSON)
				if err != nil {
					return nil, err
				}
				if pe.Blocked != nil {
					return &PendingWrite{ToolName: name, CallID: callID, ArgsJSON: argsJSON, BlockedOutput: pe.Blocked.ToModelResult().CompactJSON()}, nil
				}
				return &PendingWrite{
					ToolName:       name,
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
			},
			CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
				resp, err := h.ACI.CommitPreparedAction(ctx, &aci.PreparedEdit{
					Action:         pw.ToolName,
					URI:            pw.URI,
					ExpectedHash:   pw.ExpectedHash,
					IdempotencyKey: pw.IdempotencyKey,
					DiffPreview:    pw.DiffPreview,
					ArgsJSON:       pw.ArgsJSON,
					IsComputeDraft: true,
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
				return fmt.Sprintf(`{"ok":false,"status":"blocked","action":%q,"error":{"code":"DECLINED_BY_USER","message":"document write declined by user","hint":"kept as chat_draft without mutating formal document"}}`, pw.ToolName), nil
			},
		}
	}

	makeACIMutatingTool := func(name string) LoopTool {
		return LoopTool{
			Name:       name,
			Info:       aciInfo[name],
			ReadOnly:   false,
			MutatesDoc: true,
			PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
				pe, err := h.ACI.PrepareAction(ctx, name, argsJSON)
				if err != nil {
					return nil, err
				}
				if pe.Blocked != nil {
					return &PendingWrite{ToolName: name, CallID: callID, ArgsJSON: argsJSON, BlockedOutput: pe.Blocked.ToModelResult().CompactJSON()}, nil
				}
				return &PendingWrite{
					ToolName:       name,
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
			},
			CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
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
			},
			DeclineWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
				return fmt.Sprintf(`{"ok":false,"status":"blocked","action":%q,"error":{"code":"DECLINED_BY_USER","message":"document write declined by user","hint":"no changes committed"}}`, pw.ToolName), nil
			},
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
		{
			Name:     "viz",
			Info:     vizInfo,
			ReadOnly: false,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				out, err := vizTool.InvokableRun(ctx, argsJSON)
				if err == nil && h.Bus != nil {
					var req struct {
						Action  string `json:"action"`
						SceneID string `json:"scene_id"`
					}
					if json.Unmarshal([]byte(argsJSON), &req) == nil && (req.Action == "compose" || req.Action == "patch" || req.Action == "patch_ir") && req.SceneID != "" {
						var meta struct {
							Revision uint64 `json:"revision"`
							Rev      uint64 `json:"rev"`
						}
						_ = json.Unmarshal([]byte(out), &meta)
						rev := meta.Revision
						if rev == 0 {
							rev = meta.Rev
						}
						sid, tid := h.telemetry.activeTurn()
						h.Bus.Publish(control.HarnessEvent{
							Kind:          control.EventSceneUpdated,
							SessionID:     sid,
							TurnID:        tid,
							ToolName:      "viz",
							SceneID:       req.SceneID,
							SceneRevision: rev,
							SceneJSON:     out,
						})
					}
				}
				return out, err
			},
		},
		makeACIMutatingTool("create_plate"),
		makeACIMutatingTool("assign_samples"),
		makeACIComputeTool("prepare_solution"),
		makeACIComputeTool("serial_dilution"),
		makeACIComputeTool("calculate_seeding"),
		makeACIComputeTool("fit_standard_curve"),
		makeACIReadTool("analyze_readout", func(ctx context.Context, argsJSON string) (aci.Response, error) {
			var req aci.AnalyzeReadoutReq
			if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
				return aci.Response{}, err
			}
			return h.ACI.AnalyzeReadout(ctx, req), nil
		}),
		buildDelegateTool(h, cfg, readTool),
	}

	_ = descByName
	return tools
}

// buildLegacyTools builds the explicit historical 4-primitive tool surface
// (read, calc, viz, edit) reserved strictly for historical benchmark tests.
func buildLegacyTools(h *ScientificHarness, cfg HarnessConfig, effectiveHost *host.Host, reg *skills.Registry, mcpReg *mcp.Registry) []LoopTool {
	readTool := &ReadTool{
		Router:          cfg.Router,
		Doc:             cfg.Doc,
		Docs:            effectiveHost.Docs,
		Viz:             effectiveHost.Viz,
		Workspace:       effectiveHost.Workspace,
		WorkspaceLedger: cfg.Workspace,
		Skills:          reg,
		MCP:             mcpReg,
		SpillMaxByte:    16384,
	}
	calcTool := &CalcTool{Compute: effectiveHost.Compute}
	vizTool := h.Viz
	if vizTool != nil {
		vizTool.Telemetry = nil
	}
	editTool := &EditTool{
		Doc:             cfg.Doc,
		Docs:            effectiveHost.Docs,
		Gate:            cfg.Gate,
		WorkspaceLedger: cfg.Workspace,
		AlwaysAskEdit:   cfg.AlwaysAskEdit,
		AutoApproveEdit: cfg.AutoApproveEdit,
	}
	readInfo, _ := readTool.Info(context.Background())
	calcInfo, _ := calcTool.Info(context.Background())
	vizInfo, _ := vizTool.Info(context.Background())
	editInfo, _ := editTool.Info(context.Background())

	return []LoopTool{
		{
			Name:     "read",
			Info:     readInfo,
			ReadOnly: true,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				return runUnifiedRead(ctx, h, readTool, argsJSON)
			},
		},
		{
			Name:     "calc",
			Info:     calcInfo,
			ReadOnly: true,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				return calcTool.InvokableRun(ctx, argsJSON)
			},
		},
		{
			Name:     "viz",
			Info:     vizInfo,
			ReadOnly: false,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				return vizTool.InvokableRun(ctx, argsJSON)
			},
		},
		buildLegacyEditTool(editTool, editInfo, cfg),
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
		Desc: "Unified atomic document edit tool governed by HarnessGate + Intent WAL with automatic post-write SciGraph diagnostics. Supports: (1) action='insert' (component kind/title/preset/props), (2) action='update' (module_id/lab_action/props), (3) raw ops batches ({uri, expected_hash, idempotency_key, ops}), or (4) ledger://current state updates (ledger.upsert/resolve/remove).",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"action":          {Type: schema.String, Desc: "Optional mode: 'insert' | 'update' | 'ops' | 'ledger' (auto-inferred when omitted)"},
			"uri":             {Type: schema.String, Desc: "Target document URI (e.g. vault://exp.asterml or ledger://current)"},
			"expected_hash":   {Type: schema.String, Desc: "SHA-256 of current on-disk content (optional for ACI insert/update and ledger://current)"},
			"idempotency_key": {Type: schema.String, Desc: "Unique idempotency key per edit intent"},
			"kind":            {Type: schema.String, Desc: "For action='insert': step | param_table | checklist | timer | data_table | group_table | calculator | prose | plate | figure | attachment | subflow"},
			"title":           {Type: schema.String, Desc: "For action='insert': human-readable component title"},
			"step_id":         {Type: schema.String, Desc: "Optional enclosing step ID"},
			"preset":          {Type: schema.String, Desc: "Optional component/Wave 3-6 preset name"},
			"index":           {Type: schema.Integer, Desc: "Optional insertion index"},
			"module_id":       {Type: schema.String, Desc: "For action='update': target module ID"},
			"lab_action":      {Type: schema.String, Desc: "For action='update': lab.check | lab.param_actual | lab.plate_exclude | doc.append_note"},
			"props":           {Type: schema.Object, Desc: "Component fields for insert/update"},
			"ops": {
				Type: schema.Array,
				Desc: "For raw ops or ledger://current edits: [{command_id, args, client_ref, anchor, replacement, target_block_id, field, value}]",
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"command_id":      {Type: schema.String},
						"args":            {Type: schema.Object},
						"client_ref":      {Type: schema.String},
						"anchor":          {Type: schema.String},
						"replacement":     {Type: schema.String},
						"target_block_id": {Type: schema.String},
						"field":           {Type: schema.String},
						"value":           {Type: schema.String},
					},
				},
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

			// 1. Ledger edits execute immediately (do not touch .asterml).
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

			// 2. ACI component insert / update route.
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

			// 3. Raw hybrid / astercmd ops route.
			return prepareRawEdit(et, callID, argsJSON, cfg)
		},
		CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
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
			return commitRawEdit(et, pw)
		},
		DeclineWrite: func(_ context.Context, _ *PendingWrite) (string, error) {
			return "edit_declined_by_user", nil
		},
	}
}

func buildLegacyEditTool(et *EditTool, info *schema.ToolInfo, cfg HarnessConfig) LoopTool {
	return LoopTool{
		Name:       "edit",
		Info:       info,
		ReadOnly:   false,
		MutatesDoc: true,
		PrepareWrite: func(_ context.Context, callID, argsJSON string) (*PendingWrite, error) {
			var probe struct {
				URI string       `json:"uri"`
				Ops []editOpJSON `json:"ops"`
			}
			if err := json.Unmarshal([]byte(argsJSON), &probe); err != nil {
				return nil, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend edit args as valid JSON")
			}
			if strings.HasPrefix(probe.URI, "ledger://") {
				ops := make([]tx.EditOp, len(probe.Ops))
				for i, o := range probe.Ops {
					ops[i] = o.toEditOp()
				}
				out, err := et.runLedgerEdit(argsJSON, time.Now(), probe.URI, ops)
				if err != nil {
					return nil, err
				}
				return &PendingWrite{ToolName: "edit", CallID: callID, ArgsJSON: argsJSON, BlockedOutput: out}, nil
			}
			return prepareRawEdit(et, callID, argsJSON, cfg)
		},
		CommitWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			return commitRawEdit(et, pw)
		},
		DeclineWrite: func(_ context.Context, _ *PendingWrite) (string, error) {
			return "edit_declined_by_user", nil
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

func buildDelegateTool(h *ScientificHarness, cfg HarnessConfig, rt *ReadTool) LoopTool {
	info := &schema.ToolInfo{
		Name: "delegate",
		Desc: "Spawn an isolated read-only subagent (reusing the unified agent loop with child budget and read-only tools) to research literature, audit documents, or verify evidence without polluting the main conversation window. Returns structured JSON persisted at agent://<id>.",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"task":     {Type: schema.String, Required: true, Desc: "Focused read-only research/audit task"},
			"max_steps":{Type: schema.Integer, Desc: "Optional child tool step budget (default 6, max 12)"},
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
			res, err := RunDelegateSubagent(ctx, DelegateConfig{
				ParentSessionID: parentSID,
				ParentTurnID:    parentTID,
				Model:           cfg.Model,
				ModelProfile:    cfg.ModelProfile,
				Router:          cfg.Router,
				Skills:          h.Skills,
				MCP:             h.MCP,
				ReadTool:        rt,
				ACI:             h.ACI,
				Agents:          h.Agents,
				Bus:             h.Bus,
				Trace:           h.Trace,
				MaxToolSteps:    maxSteps,
				Query:           req.Task,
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
	ParentSessionID string
	ParentTurnID    string
	Model           einomodel.ToolCallingChatModel
	ModelProfile    *modelpkg.ModelProfile
	Router          *source.Router
	Skills          *skills.Registry
	MCP             *mcp.Registry
	ReadTool        *ReadTool
	ACI             *aci.Service
	Agents          *AgentStore
	Bus             *control.EventBus
	Trace           *tx.TraceLogger
	MaxToolSteps    int
	Query           string
}

// RunDelegateSubagent executes an isolated read-only subagent using the exact
// same runLoop engine with inherited child budget, EventBus parent/child
// attribution, TraceLogger logging, and structured JSON output yield.
func RunDelegateSubagent(ctx context.Context, cfg DelegateConfig) (*DelegateOutput, error) {
	if cfg.Model == nil {
		return nil, fmt.Errorf("delegate subagent requires a model")
	}
	agentID := fmt.Sprintf("sub-%d", loopCallSeq.Add(1))
	maxSteps := cfg.MaxToolSteps
	if maxSteps <= 0 {
		maxSteps = 6
	}
	childBudget := control.NewBudgetGuard(control.BudgetConfig{
		MaxToolSteps:     maxSteps,
		MaxSessionTokens: 0,
		WarnRatio:        0.8,
	})
	childDoom := control.NewDoomLoopGuard(2)
	rt := cfg.ReadTool
	if rt == nil {
		rt = &ReadTool{Router: cfg.Router, Skills: cfg.Skills, MCP: cfg.MCP, SpillMaxByte: 16384}
	}
	readInfo, _ := rt.Info(ctx)
	subTools := []LoopTool{
		{
			Name:     "read",
			Info:     readInfo,
			ReadOnly: true,
			Run: func(ctx context.Context, _ string, argsJSON string) (string, error) {
				return runUnifiedRead(ctx, &ScientificHarness{ACI: cfg.ACI, Agents: cfg.Agents}, rt, argsJSON)
			},
		},
	}
	if cfg.Bus != nil {
		cfg.Bus.Publish(control.HarnessEvent{
			Kind:         control.EventSubagentProgress,
			SessionID:    cfg.ParentSessionID,
			ParentTurnID: cfg.ParentTurnID,
			AgentID:      agentID,
			Text:         "started: " + cfg.Query,
		})
	}

	out, err := runLoop(ctx, LoopConfig{
		SessionID:       cfg.ParentSessionID,
		TurnID:          agentID,
		ParentTurnID:    cfg.ParentTurnID,
		AgentID:         agentID,
		Model:           cfg.Model,
		ModelProfile:    cfg.ModelProfile,
		Instruction:     "Read-only research/audit subagent. Use read to verify evidence with verbatim quotes. Never fabricate citations or numbers. Respond concisely with JSON {\"summary\":\"...\",\"findings\":[...],\"citations\":[...]} when possible.",
		Tools:           subTools,
		EnableStreaming: false,
		MaxIterations:   maxSteps + 2,
		Bus:             cfg.Bus,
		Doom:            childDoom,
		Budget:          childBudget,
		Trace:           cfg.Trace,
	}, []*schema.Message{schema.UserMessage(cfg.Query)}, nil, nil, time.Now())
	if err != nil {
		if cfg.Bus != nil {
			cfg.Bus.Publish(control.HarnessEvent{
				Kind:         control.EventSubagentProgress,
				SessionID:    cfg.ParentSessionID,
				ParentTurnID: cfg.ParentTurnID,
				AgentID:      agentID,
				IsError:      true,
				Error:        err.Error(),
			})
		}
		return nil, err
	}
	if strings.TrimSpace(out.Text) == "" {
		return nil, fmt.Errorf("research sub-context produced empty output")
	}

	result := &DelegateOutput{
		AgentID:       agentID,
		Summary:       strings.TrimSpace(out.Text),
		InputTokens:   out.InputTokens,
		OutputTokens:  out.OutputTokens,
		ToolStepsUsed: childBudget.Stats().ToolSteps,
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
	if cfg.Bus != nil {
		cfg.Bus.Publish(control.HarnessEvent{
			Kind:         control.EventSubagentProgress,
			SessionID:    cfg.ParentSessionID,
			ParentTurnID: cfg.ParentTurnID,
			AgentID:      agentID,
			Text:         "completed",
		})
	}
	return result, nil
}
