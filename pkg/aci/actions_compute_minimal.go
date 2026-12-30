package aci

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/scimath"
	"github.com/LLLin000/AsterNous/pkg/tx"
	"gopkg.in/yaml.v3"
)

// CentrifugeReq runs SC-15 bidirectional RPM <-> ×g conversion with minimal
// orthogonal inputs (XC-2026-013 / AGT-001..AGT-005).
type CentrifugeReq struct {
	DraftID      string  `json:"draft_id,omitempty"`
	Title        string  `json:"title,omitempty"`
	Rotor        string  `json:"rotor,omitempty"`
	RadiusMM     float64 `json:"r_mm,omitempty"`
	RPM          float64 `json:"rpm,omitempty"`
	RCF          float64 `json:"rcf,omitempty"`
	MaxRotorRPM  float64 `json:"max_rotor_rpm,omitempty"`
	MaxRotorRCF  float64 `json:"max_rotor_rcf,omitempty"`
	DurationMin  float64 `json:"duration_min,omitempty"`
	TempC        float64 `json:"temp_c,omitempty"`
	Commit       bool    `json:"commit,omitempty"`
	StepID       string  `json:"step_id,omitempty"`
	ExpectedHash string  `json:"expected_hash,omitempty"`
	IdemKey      string  `json:"idempotency_key,omitempty"`
}

// MasterMixComponentReq accepts a minimal component definition whose comp_mode
// is inferred from unit/role/populated fields by asterdoc (AGT-002).
type MasterMixComponentReq struct {
	Name                 string  `json:"name"`
	Stock                float64 `json:"stock,omitempty"`
	Target               float64 `json:"target,omitempty"`
	Unit                 string  `json:"unit,omitempty"`
	StockUnit            string  `json:"stock_unit,omitempty"`
	Role                 string  `json:"role,omitempty"`
	ExcludeFromMasterMix bool    `json:"exclude_from_mastermix,omitempty"`
	Note                 string  `json:"note,omitempty"`
}

// MasterMixReq runs SC-12 pooled Master Mix calculation with minimal single-source inputs.
type MasterMixReq struct {
	DraftID       string                  `json:"draft_id,omitempty"`
	Title         string                  `json:"title,omitempty"`
	PlateID       string                  `json:"plate_id,omitempty"`
	TargetScope   string                  `json:"target_scope,omitempty"`
	GroupIDs      []string                `json:"group_ids,omitempty"`
	ReactionCount int                     `json:"reaction_count,omitempty"`
	ReactionVolUL float64                 `json:"reaction_vol_ul,omitempty"`
	OveragePct    float64                 `json:"overage_pct,omitempty"`
	Components    []MasterMixComponentReq `json:"components,omitempty"`
	Commit        bool                    `json:"commit,omitempty"`
	StepID        string                  `json:"step_id,omitempty"`
	ExpectedHash  string                  `json:"expected_hash,omitempty"`
	IdemKey       string                  `json:"idempotency_key,omitempty"`
}

// ReagentBudgetReq runs SC-17 stock sufficiency & cross-unit check with zero columns boilerplate.
type ReagentBudgetReq struct {
	DraftID      string                       `json:"draft_id,omitempty"`
	Title        string                       `json:"title,omitempty"`
	Items        []asterdoc.ReagentBudgetItem `json:"items,omitempty"`
	Commit       bool                         `json:"commit,omitempty"`
	StepID       string                       `json:"step_id,omitempty"`
	ExpectedHash string                       `json:"expected_hash,omitempty"`
	IdemKey      string                       `json:"idempotency_key,omitempty"`
}

// AliquotTransferRowReq accepts a minimal 1->N aliquot row with dest_ids as single source of truth.
type AliquotTransferRowReq struct {
	SourceID       string   `json:"source_id"`
	SampleID       string   `json:"sample_id,omitempty"`
	StockVolUL     float64  `json:"stock_vol_ul"`
	DeadVolUL      float64  `json:"dead_vol_ul,omitempty"`
	DeadVolumeKind string   `json:"dead_volume_kind,omitempty"`
	AliquotVolUL   float64  `json:"aliquot_vol_ul"`
	DestIDs        []string `json:"dest_ids"`
	TargetBranch   string   `json:"target_branch,omitempty"`
}

// AliquotTransferReq runs SC-19 mass-balance verification with zero columns/dest_count duplication.
type AliquotTransferReq struct {
	DraftID      string                  `json:"draft_id,omitempty"`
	Title        string                  `json:"title,omitempty"`
	SourceRef    string                  `json:"source_ref,omitempty"`
	Rows         []AliquotTransferRowReq `json:"rows,omitempty"`
	Commit       bool                    `json:"commit,omitempty"`
	StepID       string                  `json:"step_id,omitempty"`
	ExpectedHash string                  `json:"expected_hash,omitempty"`
	IdemKey      string                  `json:"idempotency_key,omitempty"`
}

func (s *Service) commitTypedBlock(ctx context.Context, action, kind, stepID, title string, props map[string]any, expectedHash, idemKey string) Response {
	if s.modeLab() {
		return blockedResp(action, "MODE_BLOCKED", tx.ErrModeLabShield.Error(), "switch to Edit Mode before inserting scientific blocks")
	}
	_, doc, graph, _, _ := s.readSourceAndDoc()
	resolvedStep := resolveStepContainerID(doc, graph, stepID)
	args := map[string]any{
		"kind":  kind,
		"title": title,
		"props": props,
	}
	if resolvedStep != "" {
		args["step_id"] = resolvedStep
	}
	ops := []tx.EditOp{{CommandID: "block.insert", Args: args}}
	res, err := s.commitOpsCtx(ctx, expectedHash, idemKey, ops)
	if err != nil {
		return errorResp(action, "COMMIT_FAILED", err.Error(), "re-read workspace and retry with current doc_hash")
	}
	_, doc, graph, hash, _ := s.readSourceAndDoc()
	return Response{
		OK:         true,
		Status:     StatusCommitted,
		Action:     action,
		Scope:      ScopeDocument,
		DocHash:    hash,
		ObjectRefs: res.AffectedIDs,
		Result:     props,
		Delta: &DeltaSummary{
			CreatedIDs:  res.CreatedIDs,
			AffectedIDs: res.AffectedIDs,
			DiffSummary: res.DiffSummary,
		},
		Diagnostics: collectDiagnostics(doc, graph),
	}
}

func yamlFencePreview(blockMap map[string]any) string {
	b, err := yaml.Marshal(blockMap)
	if err != nil {
		return ""
	}
	return "```asterlab\n" + string(b) + "```"
}

// Centrifuge computes SC-15 RPM <-> ×g using rotor presets or explicit radius_mm.
func (s *Service) Centrifuge(ctx context.Context, req CentrifugeReq) Response {
	rMM := req.RadiusMM
	rotorName := ""
	maxRPM, maxRCF := req.MaxRotorRPM, req.MaxRotorRCF
	if strings.TrimSpace(req.Rotor) != "" {
		p, ok := asterdoc.LookupCentrifugeRotorPreset(req.Rotor)
		if !ok && rMM <= 0 {
			return errorResp("centrifuge", "INVALID_ARGS", fmt.Sprintf("unknown rotor preset %q", req.Rotor), "use f45 | a462 | fa45 | a2mtp or supply r_mm explicitly")
		}
		if ok {
			if rMM <= 0 {
				rMM = p.Radius
			}
			if maxRPM <= 0 {
				maxRPM = p.MaxRPM
			}
			if maxRCF <= 0 {
				maxRCF = p.MaxRCF
			}
			rotorName = p.Name
		}
	}
	if rMM <= 0 {
		return Response{
			OK:            true,
			Status:        StatusDraftWaitingInput,
			Action:        "centrifuge",
			Scope:         ScopeChatDraft,
			MissingParams: []string{"rotor (f45|a462|fa45|a2mtp) or r_mm"},
		}
	}
	if req.RPM > 0 && req.RCF > 0 {
		ev := scimath.ComputeCentrifuge(scimath.CentrifugeInput{Mode: "rpm_to_rcf", RadiusMM: rMM, RPM: req.RPM})
		if ev.Valid && ev.RCF > 0 && math.Abs(ev.RCF-req.RCF)/ev.RCF > 0.01 {
			return errorResp("centrifuge", "INVALID_ARGS", fmt.Sprintf("conflicting rpm=%v and rcf=%v at r_mm=%v", req.RPM, req.RCF, rMM), "provide only one of rpm or rcf")
		}
	}
	convMode := "rcf_to_rpm"
	if req.RPM > 0 && req.RCF == 0 {
		convMode = "rpm_to_rcf"
	} else if req.RCF == 0 && req.RPM == 0 {
		return Response{
			OK:            true,
			Status:        StatusDraftWaitingInput,
			Action:        "centrifuge",
			Scope:         ScopeChatDraft,
			MissingParams: []string{"rcf or rpm"},
		}
	}
	ev := scimath.ComputeCentrifuge(scimath.CentrifugeInput{
		Mode: convMode, RadiusMM: rMM, RPM: req.RPM, RCF: req.RCF,
		MaxRotorRPM: maxRPM, MaxRotorRCF: maxRCF, DurationMin: req.DurationMin, TempC: req.TempC,
	})
	if !ev.Valid {
		return blockedResp("centrifuge", "INVALID_INPUT", ev.Error, "check r_mm, rpm/rcf, duration_min, and temp_c")
	}
	title := firstNonEmptyStr(req.Title, "离心转速与离心力换算")
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("cent"))
	model := asterdoc.CentrifugeModel{
		ID: draftID, Title: title, Mode: convMode, RotorName: rotorName,
		RadiusMM: rMM, RPM: req.RPM, RCF: req.RCF,
		MaxRotorRPM: maxRPM, MaxRotorRCF: maxRCF, DurationMin: req.DurationMin, TempC: req.TempC,
	}
	blockMap := model.ToBlockMap(draftID)
	resultObj := map[string]any{
		"mode":         convMode,
		"rotor_name":   rotorName,
		"r_mm":         rMM,
		"rpm":          math.Round(ev.RPM),
		"rcf":          math.Round(ev.RCF),
		"safety_warn":  ev.SafetyWarn,
		"duration_min": req.DurationMin,
		"temp_c":       req.TempC,
	}
	widget := &DraftWidget{
		DraftID: draftID, Component: "SC-15", Title: title, Status: "draft",
		InputJSON: marshalRaw(req), ResultJSON: marshalRaw(resultObj),
		AsterMLPreview: yamlFencePreview(blockMap), TargetStepID: req.StepID,
	}
	if req.Commit {
		props := make(map[string]any, len(blockMap))
		for k, v := range blockMap {
			if k != "kind" && k != "id" && k != "schema" && k != "title" {
				props[k] = v
			}
		}
		resp := s.commitTypedBlock(ctx, "centrifuge", "calculator", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
		if resp.OK && resp.Delta != nil {
			widget.Committed = true
			widget.Status = StatusCommitted
			if len(resp.ObjectRefs) > 0 {
				widget.CommitModuleID = resp.ObjectRefs[0]
			}
			s.saveDraftWidget(widget)
			resp.DraftWidget = widget
		}
		return resp
	}
	s.saveDraftWidget(widget)
	return Response{OK: true, Status: StatusDraft, Action: "centrifuge", Scope: ScopeChatDraft, Result: resultObj, DraftWidget: widget}
}

// GroupMasterMix computes SC-12 pooled Master Mix from minimal unit-driven components.
func (s *Service) GroupMasterMix(ctx context.Context, req MasterMixReq) Response {
	if req.ReactionVolUL <= 0 {
		return Response{
			OK: true, Status: StatusDraftWaitingInput, Action: "group_mastermix", Scope: ScopeChatDraft,
			MissingParams: []string{"reaction_vol_ul"},
		}
	}
	if len(req.Components) == 0 {
		return Response{
			OK: true, Status: StatusDraftWaitingInput, Action: "group_mastermix", Scope: ScopeChatDraft,
			MissingParams: []string{"components"},
		}
	}
	overage := req.OveragePct
	if overage < 0 {
		return blockedResp("group_mastermix", "INVALID_INPUT", "overage_pct must be >= 0", "set overage_pct >= 0 (e.g. 10)")
	}
	rc := req.ReactionCount
	if rc <= 0 && strings.TrimSpace(req.PlateID) == "" {
		return Response{
			OK: true, Status: StatusDraftWaitingInput, Action: "group_mastermix", Scope: ScopeChatDraft,
			MissingParams: []string{"reaction_count or plate_id"},
		}
	}
	comps := make([]scimath.MasterMixComponent, 0, len(req.Components))
	for i, c := range req.Components {
		if strings.TrimSpace(c.Name) == "" {
			return errorResp("group_mastermix", "INVALID_ARGS", fmt.Sprintf("components[%d].name is required", i), "provide a non-empty name for each component")
		}
		rawMap := map[string]any{
			"name":       c.Name,
			"role":       c.Role,
			"unit":       c.Unit,
			"stock_unit": c.StockUnit,
		}
		if c.Stock > 0 {
			rawMap["stock"] = c.Stock
		}
		if c.Target > 0 {
			rawMap["target"] = c.Target
		}
		mode, err := asterdoc.InferMasterMixComponentMode(rawMap)
		if err != nil {
			return errorResp("group_mastermix", "INVALID_ARGS", err.Error(), "specify unit as X/M/mM/uM/nM/mg/mL/%/uL or role=water")
		}
		u := asterdoc.NormalizeUnitAlias(c.Unit)
		su := asterdoc.NormalizeUnitAlias(c.StockUnit)
		comp := scimath.MasterMixComponent{
			ID:                   fmt.Sprintf("mm-%d", i+1),
			Name:                 c.Name,
			Mode:                 mode,
			StepOrder:            i + 1,
			Role:                 c.Role,
			ExcludeFromMasterMix: c.ExcludeFromMasterMix,
			Note:                 c.Note,
		}
		switch mode {
		case scimath.MasterMixModePercent:
			comp.StockPct = c.Stock
			if comp.StockPct <= 0 {
				comp.StockPct = 100
			}
			comp.TargetPct = c.Target
		case scimath.MasterMixModeFixedVol:
			comp.PerRxnUL = c.Target
		case scimath.MasterMixModeConc:
			comp.StockConc = c.Stock
			comp.FinalConc = c.Target
			comp.StockUnit = su
			comp.FinalUnit = u
			comp.ConcUnit = u
		}
		comps = append(comps, comp)
	}

	_, doc, _, _, _ := s.readSourceAndDoc()
	srcMode := "manual"
	var tRef asterdoc.OperationTargetRef
	if strings.TrimSpace(req.PlateID) != "" {
		srcMode = "bound"
		tRef = asterdoc.OperationTargetRef{
			ContainerID: req.PlateID,
			Scope:       asterdoc.OperationTargetScope(firstNonEmptyStr(req.TargetScope, string(asterdoc.ScopeAllOccupiedWells))),
			GroupIDs:    append([]string(nil), req.GroupIDs...),
		}
	}
	title := firstNonEmptyStr(req.Title, "Master Mix 配制清单")
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("mm"))
	model := asterdoc.MasterMixBlockModel{
		Title: title, SourceMode: srcMode, TargetRef: tRef,
		ReactionCount: rc, ReactionVolUL: req.ReactionVolUL, OveragePct: overage, Components: comps,
	}
	plan, resolvedWells := asterdoc.EvalMasterMixBlock(doc, model)
	if plan.BlockingErr != "" {
		return blockedResp("group_mastermix", "VOLUME_BLOCKED", plan.BlockingErr, "adjust component volumes/concentrations so non-balance sum <= reaction_vol_ul")
	}
	blockMap := asterdoc.SerializeMasterMixToCalculator(draftID, title, model)
	resultObj := map[string]any{
		"reaction_count":        plan.ReactionCount,
		"reaction_vol_ul":       plan.ReactionVolUL,
		"overage_pct":           plan.OveragePct,
		"master_mix_per_well":   plan.MasterMixPerWellUL,
		"master_mix_total_ul":   plan.MasterMixTotalUL,
		"low_volume_warn":       plan.LowVolumeWarn,
		"resolved_well_count":   len(resolvedWells),
		"component_count":       len(plan.Rows),
		"rows":                  plan.Rows,
	}
	widget := &DraftWidget{
		DraftID: draftID, Component: "SC-12", Title: title, Status: "draft",
		InputJSON: marshalRaw(req), ResultJSON: marshalRaw(resultObj),
		AsterMLPreview: yamlFencePreview(blockMap), TargetStepID: req.StepID,
	}
	if req.Commit {
		props := make(map[string]any, len(blockMap))
		for k, v := range blockMap {
			if k != "kind" && k != "id" && k != "schema" && k != "title" {
				props[k] = v
			}
		}
		resp := s.commitTypedBlock(ctx, "group_mastermix", "calculator", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
		if resp.OK && resp.Delta != nil {
			widget.Committed = true
			widget.Status = StatusCommitted
			if len(resp.ObjectRefs) > 0 {
				widget.CommitModuleID = resp.ObjectRefs[0]
			}
			s.saveDraftWidget(widget)
			resp.DraftWidget = widget
		}
		return resp
	}
	s.saveDraftWidget(widget)
	return Response{OK: true, Status: StatusDraft, Action: "group_mastermix", Scope: ScopeChatDraft, Result: resultObj, DraftWidget: widget}
}

// ReagentBudget evaluates SC-17 stock sufficiency with cross-unit conversion and zero columns boilerplate.
func (s *Service) ReagentBudget(ctx context.Context, req ReagentBudgetReq) Response {
	if len(req.Items) == 0 {
		return Response{
			OK: true, Status: StatusDraftWaitingInput, Action: "reagent_budget", Scope: ScopeChatDraft,
			MissingParams: []string{"items"},
		}
	}
	items := make([]asterdoc.ReagentBudgetItem, 0, len(req.Items))
	for i, it := range req.Items {
		if strings.TrimSpace(it.ID) == "" {
			it.ID = fmt.Sprintf("item-%d", i+1)
		}
		it.Unit = asterdoc.NormalizeUnitAlias(it.Unit)
		it.StockUnit = asterdoc.NormalizeUnitAlias(it.StockUnit)
		items = append(items, it)
	}
	title := firstNonEmptyStr(req.Title, "试剂与耗材预算校验")
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("bud"))
	model := asterdoc.ReagentBudgetModel{ID: draftID, Title: title, Items: items}
	ev := asterdoc.EvaluateReagentBudget(model)
	blockMap := model.ToBlockMap(draftID)
	resultObj := map[string]any{
		"total_items":    ev.TotalItems,
		"shortage_count": ev.ShortageCount,
		"warnings":       ev.Warnings,
		"blocks":         ev.Blocks,
	}
	widget := &DraftWidget{
		DraftID: draftID, Component: "SC-17", Title: title, Status: "draft",
		InputJSON: marshalRaw(req), ResultJSON: marshalRaw(resultObj),
		AsterMLPreview: yamlFencePreview(blockMap), TargetStepID: req.StepID,
	}
	if req.Commit {
		props := make(map[string]any, len(blockMap))
		for k, v := range blockMap {
			if k != "kind" && k != "id" && k != "schema" && k != "title" {
				props[k] = v
			}
		}
		resp := s.commitTypedBlock(ctx, "reagent_budget", "data_table", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
		if resp.OK && resp.Delta != nil {
			widget.Committed = true
			widget.Status = StatusCommitted
			if len(resp.ObjectRefs) > 0 {
				widget.CommitModuleID = resp.ObjectRefs[0]
			}
			s.saveDraftWidget(widget)
			resp.DraftWidget = widget
		}
		return resp
	}
	s.saveDraftWidget(widget)
	return Response{OK: true, Status: StatusDraft, Action: "reagent_budget", Scope: ScopeChatDraft, Result: resultObj, DraftWidget: widget}
}

// AliquotTransfer computes SC-19 mass balance with dest_ids as single source of truth.
func (s *Service) AliquotTransfer(ctx context.Context, req AliquotTransferReq) Response {
	if len(req.Rows) == 0 {
		return Response{
			OK: true, Status: StatusDraftWaitingInput, Action: "aliquot_transfer", Scope: ScopeChatDraft,
			MissingParams: []string{"rows"},
		}
	}
	rows := make([]asterdoc.AliquotTransferRow, 0, len(req.Rows))
	for i, r := range req.Rows {
		rows = append(rows, asterdoc.AliquotTransferRow{
			ID:             fmt.Sprintf("tx-%d", i+1),
			SourceID:       r.SourceID,
			SampleID:       r.SampleID,
			StockVolUL:     r.StockVolUL,
			DeadVolUL:      r.DeadVolUL,
			DeadVolumeKind: r.DeadVolumeKind,
			AliquotVolUL:   r.AliquotVolUL,
			DestIDs:        append([]string(nil), r.DestIDs...),
			TargetBranch:   r.TargetBranch,
		})
	}
	title := firstNonEmptyStr(req.Title, "1→N 样本分装与转移")
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("aliq"))
	model := asterdoc.AliquotTransferModel{ID: draftID, Title: title, SourceRef: req.SourceRef, Rows: rows}
	ev := asterdoc.EvaluateAliquotTransfer(model)
	hasBlocking := false
	for _, iss := range ev.Issues {
		if iss.Severity == "blocking" || iss.Severity == "error" {
			hasBlocking = true
			break
		}
	}
	blockMap := model.ToBlockMap(draftID)
	resultObj := map[string]any{
		"total_stock_ul":     ev.TotalStockUL,
		"total_dispensed_ul": ev.TotalDispensedUL,
		"total_dead_ul":      ev.TotalDeadUL,
		"total_remaining_ul": ev.TotalRemainingUL,
		"total_aliquots":     ev.TotalAliquots,
		"issues":             ev.Issues,
		"has_blocking":       hasBlocking,
	}
	widget := &DraftWidget{
		DraftID: draftID, Component: "SC-19", Title: title, Status: "draft",
		InputJSON: marshalRaw(req), ResultJSON: marshalRaw(resultObj),
		AsterMLPreview: yamlFencePreview(blockMap), TargetStepID: req.StepID,
	}
	if req.Commit {
		props := make(map[string]any, len(blockMap))
		for k, v := range blockMap {
			if k != "kind" && k != "id" && k != "schema" && k != "title" {
				props[k] = v
			}
		}
		resp := s.commitTypedBlock(ctx, "aliquot_transfer", "data_table", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
		if resp.OK && resp.Delta != nil {
			widget.Committed = true
			widget.Status = StatusCommitted
			if len(resp.ObjectRefs) > 0 {
				widget.CommitModuleID = resp.ObjectRefs[0]
			}
			s.saveDraftWidget(widget)
			resp.DraftWidget = widget
		}
		return resp
	}
	s.saveDraftWidget(widget)
	return Response{OK: true, Status: StatusDraft, Action: "aliquot_transfer", Scope: ScopeChatDraft, Result: resultObj, DraftWidget: widget}
}
