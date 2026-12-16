package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/scimath"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// InsertComponentReq inserts an AsterML v2 module or heading step via astercmd.
type InsertComponentReq struct {
	Kind         string         `json:"kind"` // step | param_table | checklist | timer | data_table | group_table | calculator | prose | plate
	Title        string         `json:"title,omitempty"`
	StepID       string         `json:"step_id,omitempty"`
	Preset       string         `json:"preset,omitempty"` // for kind=step: blank|standard|timed|capture|analysis|substep
	Index        int            `json:"index,omitempty"`
	Props        map[string]any `json:"props,omitempty"`
	ExpectedHash string         `json:"expected_hash,omitempty"`
	IdemKey      string         `json:"idempotency_key,omitempty"`
}

// UpdateComponentReq updates a module by ID (or performs a ModeLab-safe lab action).
type UpdateComponentReq struct {
	ModuleID     string         `json:"module_id"`
	StepID       string         `json:"step_id,omitempty"`
	LabAction    string         `json:"lab_action,omitempty"` // "" | lab.check | lab.param_actual | lab.plate_exclude | lab.append_note
	Props        map[string]any `json:"props"`
	ExpectedHash string         `json:"expected_hash,omitempty"`
	IdemKey      string         `json:"idempotency_key,omitempty"`
}

func (s *Service) buildInsertComponentOps(req InsertComponentReq) ([]tx.EditOp, error) {
	if s.modeLab() {
		return nil, tx.ErrModeLabShield
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		return nil, fmt.Errorf("kind is required")
	}
	if kind == "step" {
		args := map[string]any{}
		if strings.TrimSpace(req.Title) != "" {
			args["title"] = strings.TrimSpace(req.Title)
		}
		if strings.TrimSpace(req.Preset) != "" {
			args["preset"] = strings.TrimSpace(req.Preset)
		}
		return []tx.EditOp{{CommandID: "step.create", Args: args}}, nil
	}
	if kind == "prose" || kind == "markdown" {
		md, _ := req.Props["markdown"].(string)
		if md == "" {
			md, _ = req.Props["text"].(string)
		}
		if md == "" {
			md = strings.TrimSpace(req.Title)
		}
		return []tx.EditOp{{CommandID: "doc.insert_markdown", Args: map[string]any{"markdown": md}}}, nil
	}
	args := map[string]any{
		"kind": kind,
	}
	if strings.TrimSpace(req.Title) != "" {
		args["title"] = strings.TrimSpace(req.Title)
	}
	if strings.TrimSpace(req.Preset) != "" {
		args["preset"] = strings.TrimSpace(req.Preset)
	}
	if strings.TrimSpace(req.StepID) != "" {
		_, doc, graph, _, _ := s.readSourceAndDoc()
		if resolvedStep := resolveStepContainerID(doc, graph, req.StepID); resolvedStep != "" {
			args["step_id"] = resolvedStep
		}
	}
	if req.Index != 0 {
		args["index"] = req.Index
	}
	if len(req.Props) > 0 {
		props := make(map[string]any, len(req.Props))
		for k, v := range req.Props {
			props[k] = v
		}
		if kind == "timer" {
			if m, _ := props["mode"].(string); strings.TrimSpace(m) == "" {
				if _, hasPhases := props["phases"]; hasPhases {
					props["mode"] = "cycle"
				} else if _, hasDur := props["duration"]; hasDur {
					props["mode"] = "countdown"
				}
			}
			if rawDur, ok := props["duration"].(string); ok {
				if parsed := parseTimerDurationString(rawDur); parsed != nil {
					props["duration"] = parsed
				}
			}
		}
		if kind == "checklist" {
			if rawItems, ok := props["items"].([]any); ok {
				normItems := make([]any, 0, len(rawItems))
				for i, rawItem := range rawItems {
					if itemMap, ok := rawItem.(map[string]any); ok {
						cp := make(map[string]any, len(itemMap)+2)
						for k, v := range itemMap {
							cp[k] = v
						}
						if lbl, _ := cp["label"].(string); strings.TrimSpace(lbl) == "" {
							if txt, _ := cp["text"].(string); strings.TrimSpace(txt) != "" {
								cp["label"] = strings.TrimSpace(txt)
							}
						}
						if id, _ := cp["id"].(string); strings.TrimSpace(id) == "" {
							cp["id"] = fmt.Sprintf("item-%d", i+1)
						}
						normItems = append(normItems, cp)
					} else {
						normItems = append(normItems, rawItem)
					}
				}
				props["items"] = normItems
			}
		}
		args["props"] = props
	}
	return []tx.EditOp{{CommandID: "block.insert", Args: args}}, nil
}

func (s *Service) InsertComponent(_ context.Context, req InsertComponentReq) Response {
	ops, err := s.buildInsertComponentOps(req)
	if err != nil {
		if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
			return blockedResp("insert_component", "MODE_BLOCKED", err.Error(), "switch to Edit Mode before inserting components")
		}
		return errorResp("insert_component", "INVALID_ARGS", err.Error(), "provide kind and valid props")
	}
	res, err := s.commitOps(req.ExpectedHash, req.IdemKey, ops)
	if err != nil {
		return errorResp("insert_component", "COMMIT_FAILED", err.Error(), "check schema fields and retry with current doc_hash")
	}
	_, doc, graph, hash, _ := s.readSourceAndDoc()
	return Response{
		OK:         true,
		Status:     StatusCommitted,
		Action:     "insert_component",
		Scope:      ScopeDocument,
		DocHash:    hash,
		ObjectRefs: res.AffectedIDs,
		Result:     map[string]any{"kind": req.Kind, "created_ids": res.CreatedIDs},
		Delta: &DeltaSummary{
			CreatedIDs:  res.CreatedIDs,
			AffectedIDs: res.AffectedIDs,
			DiffSummary: res.DiffSummary,
		},
		Diagnostics: collectDiagnostics(doc, graph),
	}
}

func (s *Service) buildUpdateComponentOps(req UpdateComponentReq) ([]tx.EditOp, error) {
	labAct := strings.TrimSpace(req.LabAction)
	if labAct != "" {
		switch labAct {
		case "lab.check", "lab.param_actual", "lab.plate_exclude", "doc.append_note":
			args := map[string]any{}
			for k, v := range req.Props {
				args[k] = v
			}
			if req.ModuleID != "" {
				if labAct == "lab.plate_exclude" {
					args["plate_id"] = req.ModuleID
				} else if labAct != "doc.append_note" {
					args["module_id"] = req.ModuleID
				}
			}
			return []tx.EditOp{{CommandID: labAct, Args: args}}, nil
		default:
			return nil, fmt.Errorf("unsupported lab_action %q", labAct)
		}
	}

	if s.modeLab() {
		return nil, tx.ErrModeLabShield
	}
	modID := strings.TrimSpace(req.ModuleID)
	if modID == "" {
		return nil, fmt.Errorf("module_id is required")
	}
	if len(req.Props) == 0 {
		return nil, fmt.Errorf("props must be non-empty")
	}
	_, doc, _, _, err := s.readSourceAndDoc()
	if err != nil && doc == nil {
		return nil, err
	}
	if _, plate := findPlateModule(doc, modID); plate != nil {
		if _, mutatingGroups := req.Props["groups"]; mutatingGroups {
			if hasRec, reason := asterdoc.PlateHasRecordedData(doc, plate); hasRec {
				return nil, fmt.Errorf("LOCKED_RECORDED_DATA: plate %s is locked (%s)", plate.ID, reason)
			}
		}
		if _, mutatingRoles := req.Props["roles"]; mutatingRoles && len(plate.PinnedWells) > 0 {
			if rolesMap, ok := req.Props["roles"].(map[string]any); ok {
				for _, pw := range plate.PinnedWells {
					up := strings.ToUpper(pw)
					if newRole, exists := rolesMap[up]; exists && fmt.Sprint(newRole) != plate.Roles[up] {
						return nil, fmt.Errorf("PINNED_WELLS_LOCKED: pinned well %s on %s cannot change role", up, plate.ID)
					}
				}
			}
		}
	}

	args := map[string]any{
		"module_id": modID,
		"props":     req.Props,
	}
	if strings.TrimSpace(req.StepID) != "" {
		args["step_id"] = strings.TrimSpace(req.StepID)
	}
	return []tx.EditOp{{CommandID: "block.update", Args: args}}, nil
}

func (s *Service) UpdateComponent(_ context.Context, req UpdateComponentReq) Response {
	ops, err := s.buildUpdateComponentOps(req)
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, tx.ErrModeLabShield.Error()):
			return blockedResp("update_component", "MODE_BLOCKED", msg, "in Lab Mode only lab.check, lab.param_actual, lab.plate_exclude, and doc.append_note are allowed")
		case strings.HasPrefix(msg, "LOCKED_RECORDED_DATA"):
			return blockedResp("update_component", "LOCKED_RECORDED_DATA", msg, "create a new plate instead of modifying recorded plate groups")
		case strings.HasPrefix(msg, "PINNED_WELLS_LOCKED"):
			return blockedResp("update_component", "PINNED_WELLS_LOCKED", msg, "pinned wells cannot be overwritten")
		default:
			return errorResp("update_component", "INVALID_ARGS", msg, "provide module_id and valid props")
		}
	}
	res, err := s.commitOps(req.ExpectedHash, req.IdemKey, ops)
	if err != nil {
		return errorResp("update_component", "COMMIT_FAILED", err.Error(), "inspect object and retry with current doc_hash")
	}
	_, doc, graph, hash, _ := s.readSourceAndDoc()
	return Response{
		OK:         true,
		Status:     StatusCommitted,
		Action:     "update_component",
		Scope:      ScopeDocument,
		DocHash:    hash,
		ObjectRefs: res.AffectedIDs,
		Delta: &DeltaSummary{
			CreatedIDs:  res.CreatedIDs,
			AffectedIDs: res.AffectedIDs,
			DiffSummary: res.DiffSummary,
		},
		Diagnostics: collectDiagnostics(doc, graph),
	}
}

// CommitDraftWidget promotes a session-scoped Chat DraftWidget into the formal
// .asterml document via HarnessGate ONLY after explicit user confirmation (B4).
func (s *Service) CommitDraftWidget(ctx context.Context, draftID string, expectedHash string) Response {
	if s.modeLab() {
		return blockedResp("commit_draft_widget", "MODE_BLOCKED", tx.ErrModeLabShield.Error(), "switch to Edit Mode before committing draft widgets to the formal document")
	}
	if s.cfg.Drafts == nil {
		return errorResp("commit_draft_widget", "DRAFT_STORE_UNAVAILABLE", "draft store not configured", "")
	}
	w, ok := s.cfg.Drafts.Get(draftID)
	if !ok {
		return errorResp("commit_draft_widget", "UNKNOWN_DRAFT", fmt.Sprintf("draft %q not found", draftID), "")
	}
	if w.Committed {
		return Response{
			OK:          true,
			Status:      StatusCommitted,
			Action:      "commit_draft_widget",
			Scope:       ScopeDocument,
			DocHash:     s.diskHash(),
			ObjectRefs:  nonEmptySlice(w.CommitModuleID),
			DraftWidget: w,
		}
	}
	if w.Status == StatusDraftWaitingInput || w.Status == "invalid" {
		return blockedResp("commit_draft_widget", "DRAFT_NOT_READY", "cannot commit incomplete or invalid trial draft to formal document", "supply valid parameters first")
	}

	var resp Response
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
			Commit:                 true,
			StepID:                 w.TargetStepID,
			ExpectedHash:           expectedHash,
		}
		if w.TargetRef != nil {
			req.PlateID = w.TargetRef.ContainerID
			req.TargetScope = string(w.TargetRef.Scope)
			req.GroupIDs = append([]string(nil), w.TargetRef.GroupIDs...)
			req.ExplicitWells = append([]string(nil), w.TargetRef.ExplicitWells...)
		}
		resp = s.CalculateSeeding(ctx, req)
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
		switch {
		case stored.Req != nil:
			req = *stored.Req
		case stored.C1V1 != nil:
			req = *stored.C1V1
			if req.Mode == "" {
				req.Mode = firstNonEmptyStr(stored.Mode, "c1v1")
			}
		default:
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
		if w.TargetRef != nil {
			if req.PlateID == "" {
				req.PlateID = w.TargetRef.ContainerID
			}
			if req.TargetScope == "" {
				req.TargetScope = string(w.TargetRef.Scope)
			}
			if len(req.GroupIDs) == 0 {
				req.GroupIDs = append([]string(nil), w.TargetRef.GroupIDs...)
			}
			if len(req.ExplicitWells) == 0 {
				req.ExplicitWells = append([]string(nil), w.TargetRef.ExplicitWells...)
			}
		}
		req.DraftID = w.DraftID
		req.Title = firstNonEmptyStr(w.Title, req.Title)
		req.Commit = true
		req.StepID = firstNonEmptyStr(w.TargetStepID, req.StepID)
		req.ExpectedHash = expectedHash
		resp = s.PrepareSolution(ctx, req)
	case "SC-13":
		var in scimath.SerialDilutionInput
		_ = json.Unmarshal(w.InputJSON, &in)
		resp = s.SerialDilution(ctx, SerialDilutionReq{
			DraftID:            w.DraftID,
			Title:              w.Title,
			TopConc:            in.TopConc,
			ConcUnit:           in.ConcUnit,
			DilutionFactor:     in.DilutionFactor,
			Steps:              in.Steps,
			IncludeZero:        in.IncludeZero,
			TargetStepVolumeUL: in.TargetStepVolumeUL,
			DeadVolumeUL:       in.DeadVolumeUL,
			Replicates:         in.Replicates,
			Mode:               in.Mode,
			TargetWells:        in.TargetWells,
			Commit:             true,
			StepID:             w.TargetStepID,
			ExpectedHash:       expectedHash,
		})
	case "SC-25":
		var stored FitStandardCurveReq
		_ = json.Unmarshal(w.InputJSON, &stored)
		stored.DraftID = w.DraftID
		stored.Title = w.Title
		stored.Commit = true
		stored.StepID = w.TargetStepID
		stored.ExpectedHash = expectedHash
		resp = s.FitStandardCurve(ctx, stored)
	default:
		return errorResp("commit_draft_widget", "UNSUPPORTED_DRAFT_COMMIT", fmt.Sprintf("component %s commit not supported", w.Component), "")
	}
	return resp
}

func parseTimerDurationString(raw string) map[string]any {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	fields := strings.Fields(s)
	if len(fields) == 2 {
		if v, err := strconv.ParseFloat(fields[0], 64); err == nil && v > 0 {
			return map[string]any{"value": v, "unit": fields[1]}
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && c != '.' {
			if i == 0 {
				return nil
			}
			v, err := strconv.ParseFloat(s[:i], 64)
			u := strings.TrimSpace(s[i:])
			if err == nil && v > 0 && u != "" {
				return map[string]any{"value": v, "unit": u}
			}
			return nil
		}
	}
	return nil
}
