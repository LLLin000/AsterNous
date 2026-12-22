package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/scimath"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// CalculateSeedingReq runs hemocytometer cell counting + cell seeding planning (SC-14).
type CalculateSeedingReq struct {
	DraftID                string   `json:"draft_id,omitempty"`
	Title                  string   `json:"title,omitempty"`
	PlateID                string   `json:"plate_id,omitempty"`
	TargetScope            string   `json:"target_scope,omitempty"` // cell_seeded_wells | all_occupied_wells | specific_groups | explicit_selection
	GroupIDs               []string `json:"group_ids,omitempty"`
	ExplicitWells          []string `json:"explicit_wells,omitempty"`
	TargetWellCount        int      `json:"target_well_count,omitempty"`
	TargetCellsPerWell     float64  `json:"target_cells_per_well"`
	VolumePerWellUL        float64  `json:"volume_per_well_ul"`
	OveragePct             float64  `json:"overage_pct,omitempty"`
	ActualStockCellsPerML  *float64 `json:"actual_stock_cells_per_ml,omitempty"`
	AvailableStockVolumeUL *float64 `json:"available_stock_volume_ul,omitempty"`
	MinPipetteWarnUL       float64  `json:"min_pipette_warn_ul,omitempty"`
	SquareCounts           []int    `json:"square_counts,omitempty"`
	DeadCounts             []int    `json:"dead_counts,omitempty"`
	DilutionFactor         float64  `json:"dilution_factor,omitempty"`
	ChamberVolumeML        float64  `json:"chamber_volume_ml,omitempty"`
	Commit                 bool     `json:"commit,omitempty"`
	StepID                 string   `json:"step_id,omitempty"`
	ExpectedHash           string   `json:"expected_hash,omitempty"`
	IdemKey                string   `json:"idempotency_key,omitempty"`
}

// PrepareSolutionReq runs 1:N simple dilution or C1*V1=C2*V2 molar/mass dilution (SC-11).
type PrepareSolutionReq struct {
	DraftID           string   `json:"draft_id,omitempty"`
	Title             string   `json:"title,omitempty"`
	Mode              string   `json:"mode,omitempty"` // ratio_dilution | c1v1 | dilution
	StockName         string   `json:"stock_name,omitempty"`
	DiluentName       string   `json:"diluent_name,omitempty"`
	RatioDenom        float64  `json:"ratio_denom,omitempty"`
	VolumePerTargetUL float64  `json:"volume_per_target_ul,omitempty"`
	TargetCount       int      `json:"target_count,omitempty"`
	OveragePct        float64  `json:"overage_pct,omitempty"`
	PlateID           string   `json:"plate_id,omitempty"`
	TargetScope       string   `json:"target_scope,omitempty"`
	GroupIDs          []string `json:"group_ids,omitempty"`
	ExplicitWells     []string `json:"explicit_wells,omitempty"`
	StockConc         float64  `json:"stock_conc,omitempty"`
	StockUnit         string   `json:"stock_unit,omitempty"`
	TargetConc        float64  `json:"target_conc,omitempty"`
	TargetUnit        string   `json:"target_unit,omitempty"`
	FinalVolume       float64  `json:"final_volume,omitempty"`
	FinalVolumeUnit   string   `json:"final_volume_unit,omitempty"`
	MW                float64  `json:"mw,omitempty"`
	MinPipetteWarnUL  float64  `json:"min_pipette_warn_ul,omitempty"`
	Commit            bool     `json:"commit,omitempty"`
	StepID            string   `json:"step_id,omitempty"`
	ExpectedHash      string   `json:"expected_hash,omitempty"`
	IdemKey           string   `json:"idempotency_key,omitempty"`
}

// SerialDilutionReq runs geometric serial dilution ladder planning (SC-13)
// using unambiguous Native-style parameters mapped deterministically to scimath.
type SerialDilutionReq struct {
	DraftID                    string   `json:"draft_id,omitempty"`
	Title                      string   `json:"title,omitempty"`
	TopConcentration           float64  `json:"top_concentration,omitempty"`
	ConcentrationUnit          string   `json:"concentration_unit,omitempty"`
	DilutionFactor             float64  `json:"dilution_factor"`
	Steps                      int      `json:"steps"`
	IncludeZero                bool     `json:"include_zero,omitempty"`
	VolumePerWellUL            float64  `json:"volume_per_well_ul,omitempty"`
	ReplicatesPerConcentration int      `json:"replicates_per_concentration,omitempty"`
	DeadVolumePerStepUL        float64  `json:"dead_volume_per_step_ul,omitempty"`
	Mode                       string   `json:"mode,omitempty"` // minimal_waste | equal_volume_discard
	TargetWells                []string `json:"target_wells,omitempty"`
	Commit                     bool     `json:"commit,omitempty"`
	StepID                     string   `json:"step_id,omitempty"`
	ExpectedHash               string   `json:"expected_hash,omitempty"`
	IdemKey                    string   `json:"idempotency_key,omitempty"`

	// Legacy aliases retained solely for programmatic/patch compatibility when primary fields are omitted.
	TopConc            float64 `json:"top_conc,omitempty"`
	ConcUnit           string  `json:"conc_unit,omitempty"`
	TargetStepVolumeUL float64 `json:"target_step_volume_ul,omitempty"`
	DeadVolumeUL       float64 `json:"dead_volume_ul,omitempty"`
	Replicates         int     `json:"replicates,omitempty"`
}

func buildOperationTargetRef(plateID, targetScope string, groupIDs, explicitWells []string) *asterdoc.OperationTargetRef {
	pid := strings.TrimSpace(plateID)
	if pid == "" {
		return nil
	}
	scope := strings.TrimSpace(targetScope)
	if scope == "" {
		switch {
		case len(groupIDs) > 0:
			scope = string(asterdoc.ScopeSpecificGroups)
		case len(explicitWells) > 0:
			scope = string(asterdoc.ScopeExplicitSelection)
		default:
			scope = string(asterdoc.ScopeAllOccupiedWells)
		}
	}
	return &asterdoc.OperationTargetRef{
		ContainerID:   pid,
		Scope:         asterdoc.OperationTargetScope(scope),
		GroupIDs:      append([]string(nil), groupIDs...),
		ExplicitWells: normWells(explicitWells),
	}
}

func attachTargetRefToCalcProps(props map[string]any, ref *asterdoc.OperationTargetRef) {
	if props == nil || ref == nil || strings.TrimSpace(ref.ContainerID) == "" {
		return
	}
	props["plate_ref"] = ref.ContainerID
	refMap := map[string]any{
		"container_id": ref.ContainerID,
	}
	if ref.OperationID != "" {
		refMap["operation_id"] = ref.OperationID
	}
	if ref.Scope != "" {
		refMap["scope"] = string(ref.Scope)
	}
	if len(ref.GroupIDs) > 0 {
		refMap["group_ids"] = append([]string(nil), ref.GroupIDs...)
	}
	if len(ref.ExplicitWells) > 0 {
		refMap["explicit_wells"] = append([]string(nil), ref.ExplicitWells...)
	}
	if len(ref.LayerFilter) > 0 {
		refMap["layer_filter"] = ref.LayerFilter
	}
	if len(ref.ExcludeRoles) > 0 {
		refMap["exclude_roles"] = append([]string(nil), ref.ExcludeRoles...)
	}
	inMap, ok := props["inputs"].(map[string]any)
	if !ok || inMap == nil {
		inMap = map[string]any{}
		props["inputs"] = inMap
	}
	inMap["plate_ref"] = ref.ContainerID
	if ref.OperationID != "" {
		inMap["operation_id"] = ref.OperationID
	}
	if ref.Scope != "" {
		inMap["target_scope"] = string(ref.Scope)
	}
	if len(ref.GroupIDs) > 0 {
		inMap["group_ids"] = append([]string(nil), ref.GroupIDs...)
	}
	if len(ref.ExplicitWells) > 0 {
		inMap["explicit_wells"] = append([]string(nil), ref.ExplicitWells...)
	}
	if len(ref.LayerFilter) > 0 {
		inMap["layer_filter"] = ref.LayerFilter
	}
	if len(ref.ExcludeRoles) > 0 {
		inMap["exclude_roles"] = append([]string(nil), ref.ExcludeRoles...)
	}
	inMap["target_ref"] = refMap
}

func (s *Service) CalculateSeeding(ctx context.Context, req CalculateSeedingReq) Response {
	revision := 1
	if strings.TrimSpace(req.DraftID) != "" && s.cfg.Drafts != nil {
		if prev, ok := s.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok && prev.Component == "SC-14" {
			rev := prev.Revision
			if rev <= 0 {
				rev = 1
			}
			revision = rev + 1
			var stored struct {
				Count   scimath.CellCountInput   `json:"count"`
				Seeding scimath.CellSeedingInput `json:"seeding"`
			}
			_ = json.Unmarshal(prev.InputJSON, &stored)
			if req.Title == "" {
				req.Title = prev.Title
			}
			if req.StepID == "" {
				req.StepID = prev.TargetStepID
			}
			if req.PlateID == "" && prev.TargetRef != nil {
				req.PlateID = prev.TargetRef.ContainerID
				if req.TargetScope == "" {
					req.TargetScope = string(prev.TargetRef.Scope)
				}
				if len(req.GroupIDs) == 0 {
					req.GroupIDs = append([]string(nil), prev.TargetRef.GroupIDs...)
				}
				if len(req.ExplicitWells) == 0 {
					req.ExplicitWells = append([]string(nil), prev.TargetRef.ExplicitWells...)
				}
			}
			if req.TargetCellsPerWell <= 0 {
				req.TargetCellsPerWell = stored.Seeding.TargetCellsPerWell
			}
			if req.VolumePerWellUL <= 0 {
				req.VolumePerWellUL = stored.Seeding.VolumePerWellUL
			}
			if req.TargetWellCount <= 0 {
				req.TargetWellCount = stored.Seeding.TargetWellCount
			}
			if req.OveragePct == 0 {
				req.OveragePct = stored.Seeding.OveragePct
			}
			if req.MinPipetteWarnUL == 0 {
				req.MinPipetteWarnUL = stored.Seeding.MinPipetteWarnUL
			}
			if req.AvailableStockVolumeUL == nil {
				req.AvailableStockVolumeUL = stored.Seeding.AvailableStockVolumeUL
			}
			if req.ActualStockCellsPerML == nil && len(req.SquareCounts) == 0 {
				req.ActualStockCellsPerML = stored.Seeding.ActualStockCellsPerML
				req.SquareCounts = append([]int(nil), stored.Count.SquareCounts...)
				req.DeadCounts = append([]int(nil), stored.Count.DeadCounts...)
			}
			if req.DilutionFactor <= 0 {
				req.DilutionFactor = stored.Count.DilutionFactor
			}
			if req.ChamberVolumeML <= 0 {
				req.ChamberVolumeML = stored.Count.ChamberVolumeML
			}
		}
	}

	var resolvedWells []string
	var targetRef *asterdoc.OperationTargetRef
	if strings.TrimSpace(req.PlateID) != "" {
		_, doc, _, _, err := s.readSourceAndDoc()
		if err != nil && doc == nil {
			return errorResp("calculate_seeding", "PARSE_ERROR", err.Error(), "fix document syntax")
		}
		wells, err := resolvePlateTargetWells(doc, req.PlateID, req.TargetScope, req.GroupIDs, req.ExplicitWells)
		if err != nil {
			return errorResp("calculate_seeding", "TARGET_RESOLVE_ERROR", err.Error(), "verify plate_id and target_scope")
		}
		resolvedWells = wells
		if req.TargetWellCount <= 0 {
			req.TargetWellCount = len(wells)
		}
		targetRef = buildOperationTargetRef(req.PlateID, firstNonEmptyStr(req.TargetScope, string(asterdoc.ScopeCellSeededWells)), req.GroupIDs, req.ExplicitWells)
	}

	var countRes *scimath.CellCountResult
	if len(req.SquareCounts) > 0 {
		cr := scimath.CountCells(scimath.CellCountInput{
			SquareCounts:    req.SquareCounts,
			DeadCounts:      req.DeadCounts,
			DilutionFactor:  req.DilutionFactor,
			ChamberVolumeML: req.ChamberVolumeML,
		})
		countRes = &cr
		if cr.HasCount && req.ActualStockCellsPerML == nil {
			v := cr.ViableCellsPerML
			req.ActualStockCellsPerML = &v
		}
	}

	seedIn := scimath.CellSeedingInput{
		TargetCellsPerWell:     req.TargetCellsPerWell,
		VolumePerWellUL:        req.VolumePerWellUL,
		TargetWellCount:        req.TargetWellCount,
		OveragePct:             req.OveragePct,
		ActualStockCellsPerML:  req.ActualStockCellsPerML,
		AvailableStockVolumeUL: req.AvailableStockVolumeUL,
		MinPipetteWarnUL:       req.MinPipetteWarnUL,
	}
	seedRes := scimath.ComputeCellSeeding(seedIn)

	title := firstNonEmptyStr(req.Title, "Cell Counting & Seeding")
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("seed"))
	resultObj := map[string]any{
		"resolved_wells": resolvedWells,
		"target_wells":   req.TargetWellCount,
		"cell_count":     countRes,
		"seeding":        seedRes,
	}
	astermlPreview := fmt.Sprintf("```asterlab\nkind: calculator\nid: %s\nschema: 1\ntitle: %s\nmode: seeding\ninputs:\n  target_cells_per_well: %v\n  volume_per_well_ul: %v\n  target_well_count: %d\n  overage_pct: %v\n```",
		draftID, title, req.TargetCellsPerWell, req.VolumePerWellUL, req.TargetWellCount, req.OveragePct)

	widgetStatus := "draft"
	var missing []string
	if seedRes.Readiness == scimath.OpReadinessDraftWaitingCount {
		widgetStatus = StatusDraftWaitingInput
		missing = []string{"actual_stock_cells_per_ml (or hemocytometer square_counts)"}
	} else if seedRes.Readiness != scimath.OpReadinessReady {
		widgetStatus = "invalid"
	}

	widget := &DraftWidget{
		DraftID:        draftID,
		Revision:       revision,
		Component:      "SC-14",
		Title:          title,
		Status:         widgetStatus,
		InputJSON:      marshalRaw(map[string]any{"count": scimath.CellCountInput{SquareCounts: req.SquareCounts, DeadCounts: req.DeadCounts, DilutionFactor: req.DilutionFactor, ChamberVolumeML: req.ChamberVolumeML}, "seeding": seedIn}),
		ResultJSON:     marshalRaw(resultObj),
		AsterMLPreview: astermlPreview,
		TargetStepID:   req.StepID,
		TargetRef:      targetRef,
	}

	if seedRes.Readiness == scimath.OpReadinessDraftWaitingCount {
		s.saveDraftWidget(widget)
		if req.Commit {
			return blockedResp("calculate_seeding", "MISSING_STOCK_COUNT", "cannot commit executable seeding recipe before cell count is measured", "provide square_counts or actual_stock_cells_per_ml; kept as chat_draft")
		}
		return Response{
			OK:            true,
			Status:        StatusDraftWaitingInput,
			Action:        "calculate_seeding",
			Scope:         ScopeChatDraft,
			Result:        resultObj,
			MissingParams: missing,
			NextSteps:     []string{"Measure hemocytometer square_counts or actual_stock_cells_per_ml and call calculate_seeding again (never invent a cell concentration)."},
			DraftWidget:   widget,
		}
	}

	if seedRes.Readiness != scimath.OpReadinessReady {
		s.saveDraftWidget(widget)
		return Response{
			OK:          false,
			Status:      StatusBlocked,
			Action:      "calculate_seeding",
			Scope:       ScopeChatDraft,
			Result:      resultObj,
			DraftWidget: widget,
			Error:       &ErrorDetail{Code: string(seedRes.Readiness), Message: seedRes.ErrorMsg, Hint: "adjust concentration, available stock volume, or target density"},
		}
	}

	if req.Commit {
		stockConc := 0.0
		if req.ActualStockCellsPerML != nil {
			stockConc = *req.ActualStockCellsPerML
		}
		stockVol := 0.0
		if seedRes.StockSuspensionUL != nil {
			stockVol = *seedRes.StockSuspensionUL
		}
		mediaVol := 0.0
		if seedRes.MediaVolumeUL != nil {
			mediaVol = *seedRes.MediaVolumeUL
		}
		var wellCountVal any = req.TargetWellCount
		var stockFormula string = fmt.Sprintf("%.10g", stockVol)
		var mediaFormula string = fmt.Sprintf("%.10g", mediaVol)
		if targetRef != nil && len(req.GroupIDs) == 0 && len(req.ExplicitWells) == 0 && targetRef.Scope == asterdoc.ScopeCellSeededWells {
			wellCountVal = fmt.Sprintf("@plate.%s.sample_wells", targetRef.ContainerID)
			stockFormula = "1000 * n_w * N_w * (1 + overage_pct / 100) / rho_stock"
			mediaFormula = "V_total - V_stock"
		}
		props := map[string]any{
			"mode": "seeding",
			"inputs": map[string]any{
				"target_cells_per_well":     req.TargetCellsPerWell,
				"volume_per_well_ul":        req.VolumePerWellUL,
				"target_well_count":         req.TargetWellCount,
				"overage_pct":               req.OveragePct,
				"actual_stock_cells_per_ml": stockConc,
			},
			"rows": []any{
				map[string]any{"key": "n_w", "label": "每孔目标细胞数", "value": req.TargetCellsPerWell, "unit": "cells"},
				map[string]any{"key": "V_w", "label": "每孔接种体积", "value": req.VolumePerWellUL, "unit": "uL"},
				map[string]any{"key": "N_w", "label": "目标孔数", "value": wellCountVal, "unit": "wells"},
				map[string]any{"key": "overage_pct", "label": "余量比例", "value": req.OveragePct, "unit": "%"},
				map[string]any{"key": "rho_stock", "label": "实测细胞悬液浓度", "value": stockConc, "unit": "cells/mL"},
				map[string]any{"key": "V_total", "label": "混悬液总体积", "formula": "V_w * N_w * (1 + overage_pct / 100)", "unit": "uL"},
				map[string]any{"key": "V_stock", "label": "取细胞母液体积", "formula": stockFormula, "unit": "uL"},
				map[string]any{"key": "V_media", "label": "补加培养基体积", "formula": mediaFormula, "unit": "uL"},
			},
		}
		attachTargetRefToCalcProps(props, targetRef)
		resp := s.commitCalculatorBlock(ctx, "calculate_seeding", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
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
	return Response{
		OK:          true,
		Status:      StatusDraft,
		Action:      "calculate_seeding",
		Scope:       ScopeChatDraft,
		Result:      resultObj,
		DraftWidget: widget,
		NextSteps:   []string{"Trial draft ready in Chat; user can tweak inputs or confirm commit to formal document."},
	}
}

func volumeToUL(v float64, unit string) float64 {
	if v <= 0 {
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "", "ul", "µl", "μl":
		return v
	case "ml":
		return v * 1000
	case "l":
		return v * 1e6
	case "nl":
		return v * 1e-3
	default:
		return v
	}
}

func (s *Service) PrepareSolution(ctx context.Context, req PrepareSolutionReq) Response {
	revision := 1
	if strings.TrimSpace(req.DraftID) != "" && s.cfg.Drafts != nil {
		if prev, ok := s.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok && prev.Component == "SC-11" {
			rev := prev.Revision
			if rev <= 0 {
				rev = 1
			}
			revision = rev + 1
			var stored struct {
				Mode         string                     `json:"mode"`
				StockLabel   string                     `json:"stock_label"`
				DiluentLabel string                     `json:"diluent_label"`
				Input        scimath.RatioDilutionInput `json:"input"`
				C1V1         *PrepareSolutionReq        `json:"c1v1"`
				Req          *PrepareSolutionReq        `json:"req"`
			}
			_ = json.Unmarshal(prev.InputJSON, &stored)
			var prevReq PrepareSolutionReq
			if stored.Req != nil {
				prevReq = *stored.Req
			} else if stored.C1V1 != nil {
				prevReq = *stored.C1V1
			} else {
				prevReq = PrepareSolutionReq{
					Mode:              firstNonEmptyStr(stored.Mode, "ratio_dilution"),
					StockName:         stored.StockLabel,
					DiluentName:       stored.DiluentLabel,
					RatioDenom:        stored.Input.RatioDenom,
					VolumePerTargetUL: stored.Input.VolumePerTargetUL,
					TargetCount:       stored.Input.TargetCount,
					OveragePct:        stored.Input.OveragePct,
					MinPipetteWarnUL:  stored.Input.MinPipetteWarnUL,
				}
			}
			if req.Title == "" {
				req.Title = firstNonEmptyStr(prevReq.Title, prev.Title)
			}
			if req.StepID == "" {
				req.StepID = firstNonEmptyStr(prevReq.StepID, prev.TargetStepID)
			}
			if req.StockName == "" {
				req.StockName = firstNonEmptyStr(prevReq.StockName, stored.StockLabel)
			}
			if req.DiluentName == "" {
				req.DiluentName = firstNonEmptyStr(prevReq.DiluentName, stored.DiluentLabel)
			}
			if req.PlateID == "" && prev.TargetRef != nil {
				req.PlateID = prev.TargetRef.ContainerID
				if req.TargetScope == "" {
					req.TargetScope = string(prev.TargetRef.Scope)
				}
				if len(req.GroupIDs) == 0 {
					req.GroupIDs = append([]string(nil), prev.TargetRef.GroupIDs...)
				}
				if len(req.ExplicitWells) == 0 {
					req.ExplicitWells = append([]string(nil), prev.TargetRef.ExplicitWells...)
				}
			} else if req.PlateID == "" {
				req.PlateID = prevReq.PlateID
				if req.TargetScope == "" {
					req.TargetScope = prevReq.TargetScope
				}
				if len(req.GroupIDs) == 0 {
					req.GroupIDs = append([]string(nil), prevReq.GroupIDs...)
				}
				if len(req.ExplicitWells) == 0 {
					req.ExplicitWells = append([]string(nil), prevReq.ExplicitWells...)
				}
			}
			if req.Mode == "" && req.RatioDenom <= 0 && req.StockConc <= 0 && req.TargetConc <= 0 {
				req.Mode = firstNonEmptyStr(prevReq.Mode, stored.Mode)
			}
			if req.RatioDenom <= 0 {
				req.RatioDenom = prevReq.RatioDenom
			}
			if req.VolumePerTargetUL <= 0 {
				req.VolumePerTargetUL = prevReq.VolumePerTargetUL
			}
			if req.TargetCount <= 0 {
				req.TargetCount = prevReq.TargetCount
			}
			if req.OveragePct == 0 {
				req.OveragePct = prevReq.OveragePct
			}
			if req.MinPipetteWarnUL <= 0 {
				req.MinPipetteWarnUL = prevReq.MinPipetteWarnUL
			}
			if req.StockConc <= 0 {
				req.StockConc = prevReq.StockConc
			}
			if req.StockUnit == "" {
				req.StockUnit = prevReq.StockUnit
			}
			if req.TargetConc <= 0 {
				req.TargetConc = prevReq.TargetConc
			}
			if req.TargetUnit == "" {
				req.TargetUnit = prevReq.TargetUnit
			}
			if req.FinalVolume <= 0 {
				req.FinalVolume = prevReq.FinalVolume
			}
			if req.FinalVolumeUnit == "" {
				req.FinalVolumeUnit = prevReq.FinalVolumeUnit
			}
			if req.MW <= 0 {
				req.MW = prevReq.MW
			}
		}
	}

	explicitFinalUL := volumeToUL(req.FinalVolume, req.FinalVolumeUnit)
	var resolvedWells []string
	var targetRef *asterdoc.OperationTargetRef
	if strings.TrimSpace(req.PlateID) != "" {
		_, doc, _, _, err := s.readSourceAndDoc()
		if err != nil && doc == nil {
			return errorResp("prepare_solution", "PARSE_ERROR", err.Error(), "fix document syntax")
		}
		wells, err := resolvePlateTargetWells(doc, req.PlateID, req.TargetScope, req.GroupIDs, req.ExplicitWells)
		if err != nil {
			return errorResp("prepare_solution", "TARGET_RESOLVE_ERROR", err.Error(), "verify plate_id and target_scope")
		}
		resolvedWells = wells
		targetRef = buildOperationTargetRef(req.PlateID, firstNonEmptyStr(req.TargetScope, string(asterdoc.ScopeAllOccupiedWells)), req.GroupIDs, req.ExplicitWells)
		// Rule A (generic SCOPE_CONFLICT): explicit target_count or explicit final_volume cannot silently
		// diverge from the resolved plate well scope.
		if len(resolvedWells) > 0 {
			if req.TargetCount > 0 && req.TargetCount != len(resolvedWells) {
				return blockedResp("prepare_solution", "SCOPE_CONFLICT",
					fmt.Sprintf("explicit target_count=%d conflicts with resolved plate scope (%d wells on %s)", req.TargetCount, len(resolvedWells), req.PlateID),
					"pass target_scope='specific_groups' with group_ids or explicit_wells, or omit plate_id for manual target_count")
			}
			scopeTotalUL := float64(len(resolvedWells)) * req.VolumePerTargetUL * (1 + req.OveragePct/100)
			if explicitFinalUL > 0 && req.VolumePerTargetUL > 0 && math.Abs(scopeTotalUL-explicitFinalUL)/math.Max(scopeTotalUL, explicitFinalUL) > 0.02 {
				return blockedResp("prepare_solution", "SCOPE_CONFLICT",
					fmt.Sprintf("explicit final_volume=%.4g uL conflicts with resolved plate scope (%d wells x %.4g uL x (1+%.4g%%) = %.4g uL on %s)",
						explicitFinalUL, len(resolvedWells), req.VolumePerTargetUL, req.OveragePct, scopeTotalUL, req.PlateID),
					"specify target_scope='specific_groups' with group_ids (or explicit_wells) matching the target subset, or omit plate_id for standalone preparation")
			}
		}
		if req.TargetCount <= 0 {
			req.TargetCount = len(wells)
		}
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if req.RatioDenom > 0 {
			mode = "ratio_dilution"
		} else if req.StockConc > 0 || req.TargetConc > 0 {
			mode = "c1v1"
		} else {
			mode = "ratio_dilution"
		}
	}
	req.Mode = mode

	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("sol"))
	title := firstNonEmptyStr(req.Title, "Working Solution Prep")

	if mode == "ratio_dilution" || mode == "simple_dilution" {
		// Rule B: never silently fall back to 1 well when per-target volume is given without target_count.
		if len(resolvedWells) == 0 {
			switch {
			case req.VolumePerTargetUL > 0 && req.TargetCount <= 0:
				return blockedResp("prepare_solution", "MISSING_TARGET_COUNT",
					"ratio_dilution with volume_per_target_ul requires explicit target_count > 0 (or plate_id scope); refusing to silently default to 1 target",
					"specify target_count > 0, bind a plate_id scope, or omit volume_per_target_ul and supply final_volume alone for total-volume dilution")
			case req.VolumePerTargetUL <= 0 && explicitFinalUL > 0:
				req.VolumePerTargetUL = explicitFinalUL
				req.TargetCount = 1
			case req.VolumePerTargetUL <= 0 && explicitFinalUL <= 0:
				return blockedResp("prepare_solution", "INVALID_INPUT",
					"ratio_dilution requires either (volume_per_target_ul + target_count) or final_volume",
					"provide per-target volume with target_count, or a total final_volume")
			}
		}
		in := scimath.RatioDilutionInput{
			RatioDenom:        req.RatioDenom,
			VolumePerTargetUL: req.VolumePerTargetUL,
			TargetCount:       req.TargetCount,
			OveragePct:        req.OveragePct,
			Mode:              "simple_dilution",
			MinPipetteWarnUL:  req.MinPipetteWarnUL,
		}
		res := scimath.ComputeRatioDilution(in)
		resultObj := map[string]any{
			"mode":           mode,
			"resolved_wells": resolvedWells,
			"stock_name":     firstNonEmptyStr(req.StockName, "Stock"),
			"diluent_name":   firstNonEmptyStr(req.DiluentName, "Diluent"),
			"calculation":    res,
		}
		widget := &DraftWidget{
			DraftID:      draftID,
			Revision:     revision,
			Component:    "SC-11",
			Title:        title,
			Status:       "draft",
			InputJSON:    marshalRaw(map[string]any{"mode": mode, "stock_label": firstNonEmptyStr(req.StockName, "Stock"), "diluent_label": firstNonEmptyStr(req.DiluentName, "Diluent"), "input": in, "req": req}),
			ResultJSON:   marshalRaw(resultObj),
			TargetStepID: req.StepID,
			TargetRef:    targetRef,
		}
		if !res.Valid {
			widget.Status = "invalid"
			s.saveDraftWidget(widget)
			return Response{
				OK:          false,
				Status:      StatusBlocked,
				Action:      "prepare_solution",
				Scope:       ScopeChatDraft,
				Result:      resultObj,
				DraftWidget: widget,
				Error:       &ErrorDetail{Code: "IMPOSSIBLE_DILUTION", Message: res.ErrorMsg, Hint: "ratio_denom must be >= 1 for simple_dilution; never clamp diluent to 0"},
			}
		}
		if req.Commit {
			var targetCountVal any = req.TargetCount
			if targetRef != nil && len(req.ExplicitWells) == 0 {
				if len(req.GroupIDs) > 0 {
					cleanGroups := make([]string, 0, len(req.GroupIDs))
					for _, g := range req.GroupIDs {
						if tg := strings.TrimSpace(g); tg != "" {
							cleanGroups = append(cleanGroups, tg)
						}
					}
					if len(cleanGroups) > 0 {
						sort.Strings(cleanGroups)
						targetCountVal = fmt.Sprintf("@plate.%s.group_wells(%s)", targetRef.ContainerID, strings.Join(cleanGroups, ","))
					}
				} else if targetRef.Scope == asterdoc.ScopeCellSeededWells {
					targetCountVal = fmt.Sprintf("@plate.%s.sample_wells", targetRef.ContainerID)
				}
			}
			props := map[string]any{
				"mode": "ratio_dilution",
				"inputs": map[string]any{
					"prep_mode":            mode,
					"ratio_denom":          req.RatioDenom,
					"volume_per_target_ul": req.VolumePerTargetUL,
					"target_count":         req.TargetCount,
					"overage_pct":          req.OveragePct,
				},
				"rows": []any{
					map[string]any{"key": "ratio_denom", "label": "稀释分母 (1:N)", "value": req.RatioDenom, "unit": "x"},
					map[string]any{"key": "vol_per_target", "label": "单目标体积", "value": req.VolumePerTargetUL, "unit": "uL"},
					map[string]any{"key": "target_count", "label": "目标数", "value": targetCountVal, "unit": "wells"},
					map[string]any{"key": "overage_pct", "label": "余量比例", "value": req.OveragePct, "unit": "%"},
					map[string]any{"key": "V_total", "label": "配制总体积", "formula": "vol_per_target * target_count * (1 + overage_pct / 100)", "unit": "uL"},
					map[string]any{"key": "V_stock", "label": "母液体积", "formula": "V_total / ratio_denom", "unit": "uL"},
					map[string]any{"key": "V_dil", "label": "稀释液体积", "formula": "V_total - V_stock", "unit": "uL"},
				},
			}
			attachTargetRefToCalcProps(props, targetRef)
			resp := s.commitCalculatorBlock(ctx, "prepare_solution", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
			if resp.OK {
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
		return Response{
			OK:          true,
			Status:      StatusDraft,
			Action:      "prepare_solution",
			Scope:       ScopeChatDraft,
			Result:      resultObj,
			DraftWidget: widget,
		}
	}

	// C1 * V1 = C2 * V2 mode (c1v1 | dilution | mass_conc | molarity).
	c1Unit := normUnit(req.StockUnit)
	c2Unit := normUnit(req.TargetUnit)
	v2 := req.FinalVolume
	v2Unit := normUnit(req.FinalVolumeUnit)
	if v2 <= 0 && req.TargetCount > 0 && req.VolumePerTargetUL > 0 {
		v2 = float64(req.TargetCount) * req.VolumePerTargetUL * (1 + req.OveragePct/100)
		v2Unit = "uL"
	}
	if v2Unit == "" {
		v2Unit = "uL"
	}
	v1UL, vDilUL, err := scimath.DilutionC1V1(req.StockConc, c1Unit, req.TargetConc, c2Unit, v2, v2Unit, req.MW)
	if err != nil {
		return blockedResp("prepare_solution", "IMPOSSIBLE_DILUTION", err.Error(), "verify stock > target concentration, units, and MW if crossing mass/molar")
	}
	totalUL := scimath.Round4(v1UL + vDilUL)
	minPip := req.MinPipetteWarnUL
	if minPip <= 0 {
		minPip = 0.5
	}
	microWarn := v1UL > 0 && v1UL < minPip
	resultObj := map[string]any{
		"mode":               mode,
		"stock_volume_ul":    v1UL,
		"diluent_volume_ul":  vDilUL,
		"total_volume_ul":    totalUL,
		"micro_pipette_warn": microWarn,
		"resolved_wells":     resolvedWells,
	}
	ratioDenom := totalUL / v1UL
	ratioIn := scimath.RatioDilutionInput{
		RatioDenom:        ratioDenom,
		VolumePerTargetUL: totalUL,
		TargetCount:       1,
		Mode:              "simple_dilution",
		MinPipetteWarnUL:  minPip,
	}
	widget := &DraftWidget{
		DraftID:      draftID,
		Revision:     revision,
		Component:    "SC-11",
		Title:        title,
		Status:       "draft",
		InputJSON:    marshalRaw(map[string]any{"mode": mode, "stock_label": firstNonEmptyStr(req.StockName, "Stock"), "diluent_label": firstNonEmptyStr(req.DiluentName, "Diluent"), "input": ratioIn, "c1v1": req, "req": req}),
		ResultJSON:   marshalRaw(resultObj),
		TargetStepID: req.StepID,
		TargetRef:    targetRef,
	}
	if req.Commit {
		rows := []any{
			map[string]any{"key": "C_1", "label": "母液浓度", "value": req.StockConc, "unit": c1Unit},
			map[string]any{"key": "C_2", "label": "目标浓度", "value": req.TargetConc, "unit": c2Unit},
			map[string]any{"key": "V_2", "label": "配制总体积", "value": totalUL, "unit": "uL"},
			map[string]any{"key": "V_1", "label": "母液体积", "formula": fmt.Sprintf("%.10g", v1UL), "unit": "uL"},
			map[string]any{"key": "V_dil", "label": "稀释液体积", "formula": fmt.Sprintf("%.10g", vDilUL), "unit": "uL"},
		}
		if targetRef != nil && req.VolumePerTargetUL > 0 && totalUL > 0 {
			frac := v1UL / totalUL
			var nwVal any = req.TargetCount
			if len(req.GroupIDs) == 0 && len(req.ExplicitWells) == 0 && targetRef.Scope == asterdoc.ScopeCellSeededWells {
				nwVal = fmt.Sprintf("@plate.%s.sample_wells", targetRef.ContainerID)
			}
			rows = []any{
				map[string]any{"key": "C_1", "label": "母液浓度", "value": req.StockConc, "unit": c1Unit},
				map[string]any{"key": "C_2", "label": "目标浓度", "value": req.TargetConc, "unit": c2Unit},
				map[string]any{"key": "vol_per_target", "label": "单目标体积", "value": req.VolumePerTargetUL, "unit": "uL"},
				map[string]any{"key": "N_w", "label": "目标孔数", "value": nwVal, "unit": "wells"},
				map[string]any{"key": "overage_pct", "label": "余量比例", "value": req.OveragePct, "unit": "%"},
				map[string]any{"key": "V_2", "label": "配制总体积", "formula": "vol_per_target * N_w * (1 + overage_pct / 100)", "unit": "uL"},
				map[string]any{"key": "V_1", "label": "母液体积", "formula": fmt.Sprintf("V_2 * %.12g", frac), "unit": "uL"},
				map[string]any{"key": "V_dil", "label": "稀释液体积", "formula": "V_2 - V_1", "unit": "uL"},
			}
		}
		props := map[string]any{
			"mode":         "dilution",
			"stock":        map[string]any{"value": req.StockConc, "unit": c1Unit},
			"target":       map[string]any{"value": req.TargetConc, "unit": c2Unit},
			"final_volume": map[string]any{"value": totalUL, "unit": "uL"},
			"inputs": map[string]any{
				"prep_mode":            mode,
				"stock_conc":           req.StockConc,
				"stock_unit":           c1Unit,
				"target_conc":          req.TargetConc,
				"target_unit":          c2Unit,
				"final_volume":         totalUL,
				"final_volume_unit":    "uL",
				"mw":                   req.MW,
				"volume_per_target_ul": req.VolumePerTargetUL,
				"target_count":         req.TargetCount,
				"overage_pct":          req.OveragePct,
			},
			"rows": rows,
		}
		attachTargetRefToCalcProps(props, targetRef)
		resp := s.commitCalculatorBlock(ctx, "prepare_solution", req.StepID, title, props, req.ExpectedHash, req.IdemKey)
		if resp.OK {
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
	return Response{
		OK:          true,
		Status:      StatusDraft,
		Action:      "prepare_solution",
		Scope:       ScopeChatDraft,
		Result:      resultObj,
		DraftWidget: widget,
	}
}

func (s *Service) SerialDilution(ctx context.Context, req SerialDilutionReq) Response {
	revision := 1
	if strings.TrimSpace(req.DraftID) != "" && s.cfg.Drafts != nil {
		if prev, ok := s.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok && prev.Component == "SC-13" {
			rev := prev.Revision
			if rev <= 0 {
				rev = 1
			}
			revision = rev + 1
			var stored scimath.SerialDilutionInput
			_ = json.Unmarshal(prev.InputJSON, &stored)
			if req.Title == "" {
				req.Title = prev.Title
			}
			if req.StepID == "" {
				req.StepID = prev.TargetStepID
			}
			if req.TopConcentration == 0 && req.TopConc == 0 {
				req.TopConcentration = stored.TopConc
			}
			if req.ConcentrationUnit == "" && req.ConcUnit == "" {
				req.ConcentrationUnit = stored.ConcUnit
			}
			if req.DilutionFactor <= 0 {
				req.DilutionFactor = stored.DilutionFactor
			}
			if req.Steps <= 0 {
				req.Steps = stored.Steps
			}
			if req.VolumePerWellUL <= 0 && req.TargetStepVolumeUL <= 0 {
				req.VolumePerWellUL = stored.TargetStepVolumeUL
			}
			if req.ReplicatesPerConcentration <= 0 && req.Replicates <= 0 {
				req.ReplicatesPerConcentration = stored.Replicates
			}
			if req.DeadVolumePerStepUL == 0 && req.DeadVolumeUL == 0 {
				req.DeadVolumePerStepUL = stored.DeadVolumeUL
			}
			if req.Mode == "" {
				req.Mode = stored.Mode
			}
			if len(req.TargetWells) == 0 {
				req.TargetWells = append([]string(nil), stored.TargetWells...)
			}
		}
	}

	topConc := req.TopConcentration
	if topConc == 0 {
		topConc = req.TopConc
	}
	concUnit := firstNonEmptyStr(req.ConcentrationUnit, req.ConcUnit)
	perWellVol := req.VolumePerWellUL
	if perWellVol == 0 {
		perWellVol = req.TargetStepVolumeUL
	}
	reps := req.ReplicatesPerConcentration
	if reps <= 0 {
		reps = req.Replicates
	}
	if reps <= 0 {
		reps = 1
	}
	deadVol := req.DeadVolumePerStepUL
	if deadVol == 0 {
		deadVol = req.DeadVolumeUL
	}

	in := scimath.SerialDilutionInput{
		TopConc:            topConc,
		ConcUnit:           normUnit(concUnit),
		DilutionFactor:     req.DilutionFactor,
		Steps:              req.Steps,
		IncludeZero:        req.IncludeZero,
		TargetStepVolumeUL: perWellVol,
		DeadVolumeUL:       deadVol,
		Replicates:         reps,
		Mode:               req.Mode,
		TargetWells:        normWells(req.TargetWells),
	}
	res := scimath.ComputeSerialDilution(in)
	var retainedPerStepUL, totalFinalRetainedUL float64
	if len(res.Steps) > 0 {
		retainedPerStepUL = res.Steps[0].RetainedUL
		for _, st := range res.Steps {
			totalFinalRetainedUL += st.RetainedUL
		}
	}
	resultObj := map[string]any{
		"mode":                       res.Mode,
		"top_concentration":          topConc,
		"concentration_unit":         normUnit(concUnit),
		"volume_per_well_ul":         perWellVol,
		"replicates_per_concentration": reps,
		"dead_volume_per_step_ul":    deadVol,
		"include_zero":               req.IncludeZero,
		"retained_per_step_ul":       retainedPerStepUL,
		"total_final_retained_ul":    totalFinalRetainedUL,
		"initial_stock_needed_ul":    res.InitialStockNeededUL,
		"total_diluent_ul":           res.TotalDiluentUL,
		"serial_dilution":            res,
	}
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("serial"))
	title := firstNonEmptyStr(req.Title, "Serial Dilution Ladder")
	widget := &DraftWidget{
		DraftID:      draftID,
		Revision:     revision,
		Component:    "SC-13",
		Title:        title,
		Status:       "draft",
		InputJSON:    marshalRaw(in),
		ResultJSON:   marshalRaw(resultObj),
		TargetStepID: req.StepID,
	}
	if !res.Valid {
		widget.Status = "invalid"
		s.saveDraftWidget(widget)
		return Response{
			OK:          false,
			Status:      StatusBlocked,
			Action:      "serial_dilution",
			Scope:       ScopeChatDraft,
			Result:      resultObj,
			DraftWidget: widget,
			Error:       &ErrorDetail{Code: "INVALID_SERIAL_DILUTION", Message: res.ErrorMsg, Hint: "check top_concentration > 0, dilution_factor > 1, steps >= 2, volume_per_well_ul > 0"},
		}
	}
	if req.Commit {
		totalRetainedUL := retainedPerStepUL * float64(len(res.Steps))
		resp := s.commitCalculatorBlock(ctx, "serial_dilution", req.StepID, title, map[string]any{
			"mode":            "serial_dilution",
			"dilution_factor": req.DilutionFactor,
			"steps_count":     req.Steps,
			"stock":           map[string]any{"value": topConc * req.DilutionFactor, "unit": normUnit(concUnit)},
			"final_volume":    map[string]any{"value": retainedPerStepUL, "unit": "uL"},
			"inputs": map[string]any{
				"top_concentration":            topConc,
				"concentration_unit":           normUnit(concUnit),
				"dilution_factor":              req.DilutionFactor,
				"steps_count":                  req.Steps,
				"include_zero":                 req.IncludeZero,
				"volume_per_well_ul":           perWellVol,
				"replicates_per_concentration": reps,
				"dead_volume_per_step_ul":      deadVol,
				"retained_per_step_ul":         retainedPerStepUL,
				"mode":                         res.Mode,
			},
			"rows": []any{
				map[string]any{"key": "top_conc", "label": "最高浓度", "value": topConc, "unit": normUnit(concUnit)},
				map[string]any{"key": "df", "label": "稀释倍数", "value": req.DilutionFactor, "unit": "x"},
				map[string]any{"key": "steps", "label": "梯度级数", "value": req.Steps, "unit": "steps"},
				map[string]any{"key": "vol_well", "label": "单孔体积", "value": perWellVol, "unit": "uL"},
				map[string]any{"key": "reps", "label": "每级复孔", "value": reps, "unit": "wells"},
				map[string]any{"key": "dead_vol", "label": "每级死体积", "value": deadVol, "unit": "uL"},
				map[string]any{"key": "V_retained", "label": "每级保留体积", "formula": "vol_well * reps + dead_vol", "unit": "uL"},
				map[string]any{"key": "V_initial_stock", "label": "初始母液需求", "formula": fmt.Sprintf("%.10g", res.InitialStockNeededUL), "unit": "uL"},
				map[string]any{"key": "V_total_diluent", "label": "总稀释液需求", "formula": fmt.Sprintf("%.10g", res.TotalDiluentUL), "unit": "uL"},
				map[string]any{"key": "V_total_retained", "label": "含对照总保留体积", "formula": fmt.Sprintf("%.10g", totalRetainedUL), "unit": "uL"},
			},
		}, req.ExpectedHash, req.IdemKey)
		if resp.OK {
			widget.Committed = true
			widget.Status = StatusCommitted
			if len(resp.ObjectRefs) > 0 {
				widget.CommitModuleID = resp.ObjectRefs[0]
			}
			s.saveDraftWidget(widget)
			resp.DraftWidget = widget
			resp.Result = resultObj
		}
		return resp
	}
	s.saveDraftWidget(widget)
	return Response{
		OK:          true,
		Status:      StatusDraft,
		Action:      "serial_dilution",
		Scope:       ScopeChatDraft,
		Result:      resultObj,
		DraftWidget: widget,
	}
}

func (s *Service) commitCalculatorBlock(ctx context.Context, action, stepID, title string, props map[string]any, expectedHash, idemKey string) Response {
	if s.modeLab() {
		return blockedResp(action, "MODE_BLOCKED", tx.ErrModeLabShield.Error(), "switch to Edit Mode before inserting calculator modules")
	}
	_, doc, graph, _, _ := s.readSourceAndDoc()
	resolvedStep := resolveStepContainerID(doc, graph, stepID)
	args := map[string]any{
		"kind":  "calculator",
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

// RecomputeDraftWidget deterministically re-evaluates a stored DraftWidget with
// patched inputs (0 LLM calls, zero formal .asterml writes) for B4 Chat editing.
func (s *Service) RecomputeDraftWidget(draftID string, patch map[string]any) (*DraftWidget, error) {
	if s.cfg.Drafts == nil {
		return nil, fmt.Errorf("draft store unavailable")
	}
	w, ok := s.cfg.Drafts.Get(draftID)
	if !ok {
		return nil, fmt.Errorf("unknown draft_id %q", draftID)
	}
	switch w.Component {
	case "SC-14":
		var stored struct {
			Count   scimath.CellCountInput   `json:"count"`
			Seeding scimath.CellSeedingInput `json:"seeding"`
		}
		_ = json.Unmarshal(w.InputJSON, &stored)
		req := CalculateSeedingReq{
			DraftID:                w.DraftID,
			Title:                  w.Title,
			TargetCellsPerWell:     stored.Seeding.TargetCellsPerWell,
			VolumePerWellUL:        stored.Seeding.VolumePerWellUL,
			TargetWellCount:        stored.Seeding.TargetWellCount,
			OveragePct:             stored.Seeding.OveragePct,
			ActualStockCellsPerML:  stored.Seeding.ActualStockCellsPerML,
			AvailableStockVolumeUL: stored.Seeding.AvailableStockVolumeUL,
			SquareCounts:           stored.Count.SquareCounts,
			DeadCounts:             stored.Count.DeadCounts,
			DilutionFactor:         stored.Count.DilutionFactor,
			ChamberVolumeML:        stored.Count.ChamberVolumeML,
			StepID:                 w.TargetStepID,
		}
		if w.TargetRef != nil {
			req.PlateID = w.TargetRef.ContainerID
			req.TargetScope = string(w.TargetRef.Scope)
			req.GroupIDs = append([]string(nil), w.TargetRef.GroupIDs...)
			req.ExplicitWells = append([]string(nil), w.TargetRef.ExplicitWells...)
		}
		applyNumericPatch(&req.TargetCellsPerWell, patch["target_cells_per_well"])
		applyNumericPatch(&req.VolumePerWellUL, patch["volume_per_well_ul"])
		applyNumericPatch(&req.OveragePct, patch["overage_pct"])
		if v, ok := asFloat(patch["target_well_count"]); ok {
			req.TargetWellCount = int(v)
		}
		if v, ok := asFloat(patch["actual_stock_cells_per_ml"]); ok {
			req.ActualStockCellsPerML = &v
		}
		if v, ok := asFloat(patch["dilution_factor"]); ok {
			req.DilutionFactor = v
		}
		if arr, ok := patch["square_counts"].([]int); ok {
			req.SquareCounts = arr
		}
		if arr, ok := patch["dead_counts"].([]int); ok {
			req.DeadCounts = arr
		}
		resp := s.CalculateSeeding(context.Background(), req)
		return resp.DraftWidget, nil

	case "SC-25":
		var stored FitStandardCurveReq
		_ = json.Unmarshal(w.InputJSON, &stored)
		stored.DraftID = w.DraftID
		stored.Title = w.Title
		stored.StepID = w.TargetStepID
		stored.Commit = false
		if m, ok := patch["model"].(string); ok && strings.TrimSpace(m) != "" {
			stored.Model = strings.TrimSpace(m)
		}
		resp := s.FitStandardCurve(context.Background(), stored)
		return resp.DraftWidget, nil

	case "SC-11":
		var stored struct {
			Mode         string                     `json:"mode"`
			StockLabel   string                     `json:"stock_label"`
			DiluentLabel string                     `json:"diluent_label"`
			Input        scimath.RatioDilutionInput `json:"input"`
			C1V1         *PrepareSolutionReq        `json:"c1v1"`
			Req          *PrepareSolutionReq        `json:"req"`
		}
		_ = json.Unmarshal(w.InputJSON, &stored)
		var req PrepareSolutionReq
		if stored.Req != nil {
			req = *stored.Req
		} else if stored.C1V1 != nil {
			req = *stored.C1V1
		} else {
			req = PrepareSolutionReq{
				Mode:              firstNonEmptyStr(stored.Mode, "ratio_dilution"),
				StockName:         stored.StockLabel,
				DiluentName:       stored.DiluentLabel,
				RatioDenom:        stored.Input.RatioDenom,
				VolumePerTargetUL: stored.Input.VolumePerTargetUL,
				TargetCount:       stored.Input.TargetCount,
				OveragePct:        stored.Input.OveragePct,
				MinPipetteWarnUL:  stored.Input.MinPipetteWarnUL,
			}
		}
		req.DraftID = w.DraftID
		req.Title = w.Title
		req.StepID = w.TargetStepID
		req.Commit = false
		if w.TargetRef != nil {
			req.PlateID = w.TargetRef.ContainerID
			req.TargetScope = string(w.TargetRef.Scope)
			req.GroupIDs = append([]string(nil), w.TargetRef.GroupIDs...)
			req.ExplicitWells = append([]string(nil), w.TargetRef.ExplicitWells...)
		}
		if m, ok := patch["mode"].(string); ok && strings.TrimSpace(m) != "" {
			req.Mode = strings.TrimSpace(m)
		}
		applyNumericPatch(&req.RatioDenom, patch["ratio_denom"])
		applyNumericPatch(&req.VolumePerTargetUL, patch["volume_per_target_ul"])
		applyNumericPatch(&req.OveragePct, patch["overage_pct"])
		applyNumericPatch(&req.StockConc, patch["stock_conc"])
		applyNumericPatch(&req.TargetConc, patch["target_conc"])
		applyNumericPatch(&req.FinalVolume, patch["final_volume"])
		applyNumericPatch(&req.MW, patch["mw"])
		if v, ok := asFloat(patch["target_count"]); ok {
			req.TargetCount = int(v)
		}
		resp := s.PrepareSolution(context.Background(), req)
		return resp.DraftWidget, nil

	case "SC-13":
		var stored scimath.SerialDilutionInput
		_ = json.Unmarshal(w.InputJSON, &stored)
		req := SerialDilutionReq{
			DraftID:                    w.DraftID,
			Title:                      w.Title,
			TopConcentration:           stored.TopConc,
			ConcentrationUnit:          stored.ConcUnit,
			DilutionFactor:             stored.DilutionFactor,
			Steps:                      stored.Steps,
			IncludeZero:                stored.IncludeZero,
			VolumePerWellUL:            stored.TargetStepVolumeUL,
			DeadVolumePerStepUL:        stored.DeadVolumeUL,
			ReplicatesPerConcentration: stored.Replicates,
			Mode:                       stored.Mode,
			TargetWells:                stored.TargetWells,
			StepID:                     w.TargetStepID,
		}
		applyNumericPatch(&req.TopConcentration, patch["top_concentration"])
		applyNumericPatch(&req.TopConcentration, patch["top_conc"])
		applyNumericPatch(&req.DilutionFactor, patch["dilution_factor"])
		applyNumericPatch(&req.VolumePerWellUL, patch["volume_per_well_ul"])
		applyNumericPatch(&req.VolumePerWellUL, patch["target_step_volume_ul"])
		applyNumericPatch(&req.DeadVolumePerStepUL, patch["dead_volume_per_step_ul"])
		applyNumericPatch(&req.DeadVolumePerStepUL, patch["dead_volume_ul"])
		if v, ok := asFloat(patch["steps"]); ok {
			req.Steps = int(v)
		}
		if v, ok := asFloat(patch["replicates_per_concentration"]); ok {
			req.ReplicatesPerConcentration = int(v)
		} else if v, ok := asFloat(patch["replicates"]); ok {
			req.ReplicatesPerConcentration = int(v)
		}
		resp := s.SerialDilution(context.Background(), req)
		return resp.DraftWidget, nil

	default:
		return w, nil
	}
}

func applyNumericPatch(dst *float64, raw any) {
	if dst == nil || raw == nil {
		return
	}
	if v, ok := asFloat(raw); ok {
		*dst = v
	}
}

func asFloat(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}
