package aci

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/LLLin000/AsterCore/analysis"
	"github.com/LLLin000/AsterCore/asterdoc"
)

// StandardPointInput is one calibration point for fit_standard_curve.
type StandardPointInput struct {
	Conc     float64 `json:"conc"`
	Signal   float64 `json:"signal"`
	Excluded bool    `json:"excluded,omitempty"`
}

// UnknownSampleReq is one unknown sample for back-calculation.
type UnknownSampleReq struct {
	SampleID       string  `json:"sample_id"`
	Signal         float64 `json:"signal"`
	DilutionFactor float64 `json:"dilution_factor,omitempty"`
}

// FitStandardCurveReq fits a calibration curve and back-calculates unknowns (SC-25).
type FitStandardCurveReq struct {
	DraftID      string               `json:"draft_id,omitempty"`
	Title        string               `json:"title,omitempty"`
	Model        string               `json:"model,omitempty"` // ols | wls_1_x | wls_1_x2 | 4pl
	ConcUnit     string               `json:"conc_unit,omitempty"`
	SignalLabel  string               `json:"signal_label,omitempty"`
	Standards    []StandardPointInput `json:"standards"`
	Unknowns     []UnknownSampleReq   `json:"unknowns,omitempty"`
	Commit       bool                 `json:"commit,omitempty"`
	StepID       string               `json:"step_id,omitempty"`
	ExpectedHash string               `json:"expected_hash,omitempty"`
	IdemKey      string               `json:"idempotency_key,omitempty"`
}

// ReadoutCellInput represents one observation row for analyze_readout.
type ReadoutCellInput struct {
	PlateID       string   `json:"plate_id,omitempty"`
	Well          string   `json:"well,omitempty"`
	SampleLinkage string   `json:"sample_linkage,omitempty"`
	Group         string   `json:"group,omitempty"`
	SampleID      string   `json:"sample_id,omitempty"`
	Gene          string   `json:"gene,omitempty"`
	Replicate     int      `json:"replicate,omitempty"`
	Value         *float64 `json:"value"`
	Status        string   `json:"status,omitempty"` // raw | missing | invalid | undetected | excluded
}

// DosePointInput represents one replicate observation for 4PL IC50 fitting.
type DosePointInput struct {
	Dose      float64 `json:"dose"`
	Response  float64 `json:"response"`
	Group     string  `json:"group,omitempty"`
	Replicate int     `json:"replicate,omitempty"`
	Excluded  bool    `json:"excluded,omitempty"`
}

// AnalyzeReadoutReq runs CCK-8, 4PL dose-response, RT-qPCR, or 4-state heatmap analysis (SC-24/26/28).
type AnalyzeReadoutReq struct {
	DraftID           string             `json:"draft_id,omitempty"`
	Title             string             `json:"title,omitempty"`
	Kind              string             `json:"kind"` // cck8 | dose_response | qpcr | plate_heatmap
	DataTableID       string             `json:"data_table_id,omitempty"`
	PlateID           string             `json:"plate_id,omitempty"`
	ValueColumn       string             `json:"value_column,omitempty"`
	ControlGroup      string             `json:"control_group,omitempty"`
	BlankMode         string             `json:"blank_mode,omitempty"` // none | already_subtracted | group | fixed_value
	BlankGroup        string             `json:"blank_group,omitempty"`
	BlankValue        *float64           `json:"blank_value,omitempty"`
	SampleLinkage     string             `json:"sample_linkage,omitempty"`     // shared_units | independent_units
	NormalizationMode string             `json:"normalization_mode,omitempty"` // ratio_to_control | blank_subtracted_viability
	TargetGene        string             `json:"target_gene,omitempty"`
	ReferenceGene     string             `json:"reference_gene,omitempty"`
	CalibratorSample  string             `json:"calibrator_sample,omitempty"`
	Group             string             `json:"group,omitempty"`
	DoseUnit          string             `json:"dose_unit,omitempty"`
	Cells             []ReadoutCellInput `json:"cells,omitempty"`
	DosePoints        []DosePointInput   `json:"dose_points,omitempty"`
}

func (s *Service) FitStandardCurve(ctx context.Context, req FitStandardCurveReq) Response {
	modelName := strings.ToLower(strings.TrimSpace(req.Model))
	if modelName == "" {
		modelName = string(analysis.StandardCurveOLS)
	}
	pts := make([]analysis.StandardPoint, 0, len(req.Standards))
	for _, p := range req.Standards {
		pts = append(pts, analysis.StandardPoint{
			Concentration: p.Conc,
			Signal:        p.Signal,
			Excluded:      p.Excluded,
		})
	}
	fit := analysis.FitStandardCurve(pts, analysis.StandardCurveModel(modelName))

	unks := make([]analysis.UnknownSampleInput, 0, len(req.Unknowns))
	for _, u := range req.Unknowns {
		unks = append(unks, analysis.UnknownSampleInput{
			SampleID:       u.SampleID,
			Signal:         u.Signal,
			DilutionFactor: u.DilutionFactor,
		})
	}
	back := analysis.BackCalculateUnknowns(fit, unks)

	var outOfRange []string
	for _, u := range back {
		if u.RangeFlag != "ok" {
			outOfRange = append(outOfRange, fmt.Sprintf("%s (signal=%.4g): flag=%s — do NOT clamp to calibration bounds; dilute and re-assay if >ULOQ", u.SampleID, u.Signal, u.RangeFlag))
		}
	}

	resultObj := map[string]any{
		"fit":                   standardCurveFitToJSONSafe(fit),
		"unknowns":              back,
		"out_of_range_warnings": outOfRange,
		"conc_unit":             firstNonEmptyStr(normUnit(req.ConcUnit), "ug/mL"),
		"signal_label":          firstNonEmptyStr(req.SignalLabel, "Signal"),
	}
	revision := 1
	if strings.TrimSpace(req.DraftID) != "" && s.cfg.Drafts != nil {
		if prev, ok := s.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok && prev.Component == "SC-25" {
			rev := prev.Revision
			if rev <= 0 {
				rev = 1
			}
			revision = rev + 1
		}
	}
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("std"))
	title := firstNonEmptyStr(req.Title, "Standard Curve Fit")
	widget := &DraftWidget{
		DraftID:      draftID,
		Revision:     revision,
		Component:    "SC-25",
		Title:        title,
		Status:       "draft",
		InputJSON:    marshalRaw(req),
		ResultJSON:   marshalRaw(resultObj),
		TargetStepID: req.StepID,
	}
	if !fit.Converged {
		widget.Status = "invalid"
		s.saveDraftWidget(widget)
		return Response{
			OK:          false,
			Status:      StatusBlocked,
			Action:      "fit_standard_curve",
			Scope:       ScopeChatDraft,
			Result:      resultObj,
			DraftWidget: widget,
			Error:       &ErrorDetail{Code: "CURVE_FIT_FAILED", Message: fit.ErrorMsg, Hint: "provide >= 2 valid calibration standards (or >= 4 for 4pl)"},
		}
	}

	if req.Commit {
		rawStds := make([]map[string]any, 0, len(req.Standards))
		for _, p := range req.Standards {
			rawStds = append(rawStds, map[string]any{"conc": p.Conc, "signal": p.Signal, "excluded": p.Excluded})
		}
		rawUnk := make([]map[string]any, 0, len(req.Unknowns))
		for _, u := range req.Unknowns {
			rawUnk = append(rawUnk, map[string]any{"sample_id": u.SampleID, "signal": u.Signal, "dilution_factor": u.DilutionFactor})
		}
		resp := s.commitCalculatorBlock(ctx, "fit_standard_curve", req.StepID, title, map[string]any{
			"mode": "standard_curve",
			"inputs": map[string]any{
				"model":        modelName,
				"conc_unit":    firstNonEmptyStr(normUnit(req.ConcUnit), "ug/mL"),
				"signal_label": firstNonEmptyStr(req.SignalLabel, "Signal"),
				"standards":    rawStds,
				"unknowns":     rawUnk,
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
		Action:      "fit_standard_curve",
		Scope:       ScopeChatDraft,
		Result:      resultObj,
		DraftWidget: widget,
		NextSteps:   outOfRange,
	}
}

func (s *Service) AnalyzeReadout(_ context.Context, req AnalyzeReadoutReq) Response {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		if len(req.DosePoints) > 0 {
			kind = "dose_response"
		} else if req.TargetGene != "" {
			kind = "qpcr"
		} else {
			kind = "cck8"
		}
	}

	revision := 1
	if strings.TrimSpace(req.DraftID) != "" && s.cfg.Drafts != nil {
		if prev, ok := s.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok {
			rev := prev.Revision
			if rev <= 0 {
				rev = 1
			}
			revision = rev + 1
		}
	}
	draftID := firstNonEmptyStr(req.DraftID, s.cfg.Drafts.NextID("ro"))
	title := firstNonEmptyStr(req.Title, "Readout Analysis")

	if kind == "dose_response" {
		pts := make([]analysis.DosePoint, 0, len(req.DosePoints))
		for i, p := range req.DosePoints {
			rep := p.Replicate
			if rep <= 0 {
				rep = i + 1
			}
			pts = append(pts, analysis.DosePoint{
				Dose:      p.Dose,
				Response:  p.Response,
				Group:     firstNonEmptyStr(p.Group, req.Group, "Treatment"),
				Replicate: rep,
				Excluded:  p.Excluded,
			})
		}
		res := analysis.AnalyzeDoseResponse(pts, firstNonEmptyStr(req.Group))
		resultObj := map[string]any{
			"kind":          "dose_response",
			"dose_unit":     firstNonEmptyStr(normUnit(req.DoseUnit), "uM"),
			"dose_response": res,
		}
		widget := &DraftWidget{
			DraftID:    draftID,
			Revision:   revision,
			Component:  "SC-26",
			Title:      title,
			Status:     "draft",
			InputJSON:  marshalRaw(req),
			ResultJSON: marshalRaw(resultObj),
		}
		if !res.Converged {
			widget.Status = "invalid"
			s.saveDraftWidget(widget)
			return Response{
				OK:          false,
				Status:      StatusBlocked,
				Action:      "analyze_readout",
				Scope:       ScopeChatDraft,
				Result:      resultObj,
				DraftWidget: widget,
				Error:       &ErrorDetail{Code: "IC50_NOT_IDENTIFIABLE", Message: res.ConvergenceError, Hint: "need >= 4 distinct positive doses and >= 20% dynamic range with IC50 inside tested range"},
			}
		}
		s.saveDraftWidget(widget)
		return Response{
			OK:          true,
			Status:      StatusDraft,
			Action:      "analyze_readout",
			Scope:       ScopeChatDraft,
			Result:      resultObj,
			DraftWidget: widget,
		}
	}

	// Load cells either inline or from document data_table.
	cells, plateExcluded, tableRef, err := s.resolveAnalysisCells(req)
	if err != nil {
		code := "DATA_LOAD_ERROR"
		hint := "pass valid cells or an existing data_table_id"
		switch {
		case strings.HasPrefix(err.Error(), "AMBIGUOUS_DATA_TABLE"):
			code = "AMBIGUOUS_DATA_TABLE"
			hint = "specify data_table_id explicitly from the candidate list"
		case strings.HasPrefix(err.Error(), "AMBIGUOUS_VALUE_COLUMN"):
			code = "AMBIGUOUS_VALUE_COLUMN"
			hint = "specify value_column explicitly from the candidate list"
		}
		return errorResp("analyze_readout", code, err.Error(), hint)
	}

	switch kind {
	case "cck8":
		ctrl := strings.TrimSpace(req.ControlGroup)
		if ctrl == "" {
			ctrl = "ctrl"
		}
		opts := analysis.CCK8Options{
			SampleLinkage:     req.SampleLinkage,
			BlankMode:         req.BlankMode,
			BlankGroup:        req.BlankGroup,
			BlankValue:        req.BlankValue,
			NormalizationMode: req.NormalizationMode,
		}
		res, aerr := analysis.AnalyzeCCK8WithOptions(cells, ctrl, analysis.Provenance{BatchID: "aci", EventID: draftID}, opts)
		if aerr != nil {
			code := "ANALYSIS_BLOCKED"
			if strings.Contains(aerr.Error(), "跨板") {
				code = "CROSS_PLATE_LINKAGE_REQUIRED"
			}
			return blockedResp("analyze_readout", code, aerr.Error(), "specify sample_linkage (shared_units | independent_units), control_group, and blank_mode")
		}
		viabilities := map[string]float64{}
		for _, g := range res.Groups {
			viabilities[g.Group] = math.Round(g.RelativeActivity*10000) / 100
		}
		resultObj := map[string]any{
			"kind":            "cck8",
			"data_table_id":   tableRef,
			"plate_excluded":  plateExcluded,
			"cck8":            res,
			"viability_pct":   viabilities,
			"four_state_note": "missing, invalid, undetected, and excluded observations are strictly excluded and never coerced to 0.",
		}
		widget := &DraftWidget{
			DraftID:    draftID,
			Revision:   revision,
			Component:  "SC-24",
			Title:      title,
			Status:     "draft",
			InputJSON:  marshalRaw(req),
			ResultJSON: marshalRaw(resultObj),
		}
		s.saveDraftWidget(widget)
		return Response{
			OK:          true,
			Status:      StatusDraft,
			Action:      "analyze_readout",
			Scope:       ScopeChatDraft,
			ObjectRefs:  nonEmptySlice(tableRef),
			Result:      resultObj,
			DraftWidget: widget,
		}

	case "qpcr":
		res, qerr := analysis.AnalyzeQPCR(cells, req.TargetGene, req.ReferenceGene, req.CalibratorSample, analysis.Provenance{BatchID: "aci", EventID: draftID})
		if qerr != nil {
			return blockedResp("analyze_readout", "QPCR_ANALYSIS_ERROR", qerr.Error(), "provide distinct target_gene, reference_gene, and calibrator_sample")
		}
		resultObj := map[string]any{
			"kind":          "qpcr",
			"data_table_id": tableRef,
			"qpcr":          res,
		}
		widget := &DraftWidget{
			DraftID:    draftID,
			Revision:   revision,
			Component:  "SC-26",
			Title:      title,
			Status:     "draft",
			InputJSON:  marshalRaw(req),
			ResultJSON: marshalRaw(resultObj),
		}
		s.saveDraftWidget(widget)
		return Response{
			OK:          true,
			Status:      StatusDraft,
			Action:      "analyze_readout",
			Scope:       ScopeChatDraft,
			ObjectRefs:  nonEmptySlice(tableRef),
			Result:      resultObj,
			DraftWidget: widget,
		}

	case "plate_heatmap":
		summary := summarizeFourStateCells(cells)
		resultObj := map[string]any{
			"kind":          "plate_heatmap",
			"data_table_id": tableRef,
			"summary":       summary,
			"cells":         cells,
		}
		widget := &DraftWidget{
			DraftID:    draftID,
			Revision:   revision,
			Component:  "SC-24",
			Title:      title,
			Status:     "draft",
			InputJSON:  marshalRaw(req),
			ResultJSON: marshalRaw(resultObj),
		}
		s.saveDraftWidget(widget)
		return Response{
			OK:          true,
			Status:      StatusDraft,
			Action:      "analyze_readout",
			Scope:       ScopeChatDraft,
			ObjectRefs:  nonEmptySlice(tableRef),
			Result:      resultObj,
			DraftWidget: widget,
		}

	default:
		return errorResp("analyze_readout", "INVALID_ARGS", fmt.Sprintf("unsupported readout kind %q", kind), "use cck8, dose_response, qpcr, or plate_heatmap")
	}
}

func (s *Service) resolveAnalysisCells(req AnalyzeReadoutReq) ([]analysis.Cell, []string, string, error) {
	if len(req.Cells) > 0 {
		out := make([]analysis.Cell, 0, len(req.Cells))
		for _, c := range req.Cells {
			st := normalizeCellStatus(c.Status, c.Value)
			var val *float64
			if st == analysis.Raw && c.Value != nil {
				v := *c.Value
				val = &v
			}
			rep := c.Replicate
			if rep <= 0 {
				rep = 1
			}
			out = append(out, analysis.Cell{
				PlateID:       c.PlateID,
				SampleLinkage: c.SampleLinkage,
				Group:         c.Group,
				SampleID:      c.SampleID,
				Gene:          c.Gene,
				Replicate:     rep,
				Value:         val,
				Status:        st,
			})
		}
		return out, nil, "", nil
	}

	_, doc, _, _, err := s.readSourceAndDoc()
	if err != nil && doc == nil {
		return nil, nil, "", err
	}
	var matchingDTs []asterdoc.Module
	var allDTIDs []string
	for _, m := range flattenModules(doc.Modules) {
		if m.Kind != "data_table" {
			continue
		}
		allDTIDs = append(allDTIDs, m.ID)
		if req.DataTableID == "" || strings.EqualFold(m.ID, req.DataTableID) {
			matchingDTs = append(matchingDTs, m)
		}
	}
	if req.DataTableID == "" && len(matchingDTs) > 1 {
		return nil, nil, "", fmt.Errorf("AMBIGUOUS_DATA_TABLE: multiple data_table modules exist (%s); specify data_table_id explicitly", strings.Join(allDTIDs, ", "))
	}
	if len(matchingDTs) == 0 {
		return nil, nil, "", fmt.Errorf("data_table %q not found", req.DataTableID)
	}
	dtMod := &matchingDTs[0]

	plateID := firstNonEmptyStr(req.PlateID, fmtString(dtMod.Data["container_ref"]))
	excludedSet := map[string]bool{}
	var plateExcluded []string
	var wellToGroup map[string]string
	if plateID != "" {
		if _, p := findPlateModule(doc, plateID); p != nil {
			wellToGroup = p.WellGroups()
			for _, ew := range p.ExcludedWells {
				nw := strings.ToUpper(strings.TrimSpace(ew))
				excludedSet[nw] = true
				plateExcluded = append(plateExcluded, nw)
			}
		}
	}

	valCol := strings.TrimSpace(req.ValueColumn)
	if valCol == "" {
		var numCols []string
		if cols, ok := dtMod.Data["columns"].([]any); ok {
			for _, rawC := range cols {
				if cm, ok := rawC.(map[string]any); ok {
					vk, _ := cm["value_kind"].(string)
					if vk == "number" {
						if k, _ := cm["key"].(string); k != "" {
							numCols = append(numCols, k)
						}
					}
				}
			}
		}
		if len(numCols) > 1 {
			return nil, nil, "", fmt.Errorf("AMBIGUOUS_VALUE_COLUMN: multiple numeric columns in data_table %q (%s); specify value_column explicitly", dtMod.ID, strings.Join(numCols, ", "))
		}
		if len(numCols) == 1 {
			valCol = numCols[0]
		}
	}
	if valCol == "" {
		valCol = "value"
	}

	rawRows, _ := dtMod.Data["rows"].([]any)
	cells := make([]analysis.Cell, 0, len(rawRows))
	for i, rawR := range rawRows {
		rm, ok := rawR.(map[string]any)
		if !ok {
			continue
		}
		well := strings.ToUpper(strings.TrimSpace(firstNonEmptyStr(fmtString(rm["well"]), fmtString(rm["well_id"]))))
		grp := firstNonEmptyStr(fmtString(rm["group"]), wellToGroup[well])
		rowPlate := firstNonEmptyStr(fmtString(rm["plate_id"]), plateID)
		sid := fmtString(rm["sample_id"])
		gene := fmtString(rm["gene"])
		statusStr := fmtString(rm["status"])
		var valPtr *float64
		if f, ok := asFloat(rm[valCol]); ok {
			valPtr = &f
		}
		if well != "" && excludedSet[well] {
			statusStr = string(analysis.Excluded)
		}
		st := normalizeCellStatus(statusStr, valPtr)
		if st != analysis.Raw {
			valPtr = nil
		}
		rep := 1
		if rf, ok := asFloat(rm["replicate"]); ok && rf > 0 {
			rep = int(rf)
		} else {
			_ = i
		}
		cells = append(cells, analysis.Cell{
			PlateID:   rowPlate,
			Group:     grp,
			SampleID:  sid,
			Gene:      gene,
			Replicate: rep,
			Value:     valPtr,
			Status:    st,
		})
	}
	return cells, plateExcluded, dtMod.ID, nil
}

func normalizeCellStatus(raw string, val *float64) analysis.CellStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "missing", "na", "empty":
		return analysis.Missing
	case "invalid", "error", "contaminated", "bubble":
		return analysis.Invalid
	case "undetected", "below_lod", "no_amplification":
		return analysis.Undetected
	case "excluded":
		return analysis.Excluded
	case "raw", "":
		if val == nil || math.IsNaN(*val) || math.IsInf(*val, 0) {
			return analysis.Missing
		}
		return analysis.Raw
	default:
		if val == nil {
			return analysis.Missing
		}
		return analysis.Raw
	}
}

func summarizeFourStateCells(cells []analysis.Cell) map[string]any {
	var rawN, missN, invN, undetN, exclN int
	sum := 0.0
	minV, maxV := math.Inf(1), math.Inf(-1)
	for _, c := range cells {
		switch c.Status {
		case analysis.Raw:
			if c.Value != nil {
				rawN++
				sum += *c.Value
				if *c.Value < minV {
					minV = *c.Value
				}
				if *c.Value > maxV {
					maxV = *c.Value
				}
			} else {
				missN++
			}
		case analysis.Missing:
			missN++
		case analysis.Invalid:
			invN++
		case analysis.Undetected:
			undetN++
		case analysis.Excluded:
			exclN++
		}
	}
	out := map[string]any{
		"total":      len(cells),
		"raw":        rawN,
		"missing":    missN,
		"invalid":    invN,
		"undetected": undetN,
		"excluded":   exclN,
	}
	if rawN > 0 {
		out["mean_raw"] = sum / float64(rawN)
		out["min_raw"] = minV
		out["max_raw"] = maxV
	}
	return out
}

func fmtString(v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func nonEmptySlice(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

func finitePtr(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	c := v
	return &c
}

func finiteSlicePtrs(vals []float64) []*float64 {
	if vals == nil {
		return nil
	}
	out := make([]*float64, len(vals))
	for i, v := range vals {
		out[i] = finitePtr(v)
	}
	return out
}

// standardCurveFitToJSONSafe converts non-finite floats (e.g. NaN relative error
// at Conc=0 from AsterCore/analysis) into JSON null so Response.JSON never fails.
func standardCurveFitToJSONSafe(fit analysis.StandardCurveFitResult) map[string]any {
	return map[string]any{
		"Model":              fit.Model,
		"Converged":          fit.Converged,
		"ErrorMsg":           fit.ErrorMsg,
		"Slope":              finitePtr(fit.Slope),
		"Intercept":          finitePtr(fit.Intercept),
		"Top":                finitePtr(fit.Top),
		"Bottom":             finitePtr(fit.Bottom),
		"EC50":               finitePtr(fit.EC50),
		"HillSlope":          finitePtr(fit.HillSlope),
		"R2":                 finitePtr(fit.R2),
		"RMSE":               finitePtr(fit.RMSE),
		"CalibrationMin":     finitePtr(fit.CalibrationMin),
		"CalibrationMax":     finitePtr(fit.CalibrationMax),
		"HasAcceptedRange":   fit.HasAcceptedRange,
		"AcceptedMin":        finitePtr(fit.AcceptedMin),
		"AcceptedMax":        finitePtr(fit.AcceptedMax),
		"AcceptedPointCount": fit.AcceptedPointCount,
		"LLOQ":               finitePtr(fit.LLOQ),
		"ULOQ":               finitePtr(fit.ULOQ),
		"Residuals":          finiteSlicePtrs(fit.Residuals),
		"BackCalculated":     finiteSlicePtrs(fit.BackCalculated),
		"RelativeErrorsPct":  finiteSlicePtrs(fit.RelativeErrorsPct),
	}
}
