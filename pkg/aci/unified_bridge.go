package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

// PreparedEdit is a gob-free, pure-JSON representation of a pending mutating
// ACI action ready for unified approval gating and deterministic commit.
type PreparedEdit struct {
	Action         string          `json:"action"`
	URI            string          `json:"uri"`
	ExpectedHash   string          `json:"expected_hash"`
	IdempotencyKey string          `json:"idempotency_key"`
	DiffPreview    string          `json:"diff_preview"`
	OpsJSON        json.RawMessage `json:"ops_json,omitempty"`
	ArgsJSON       string          `json:"args_json,omitempty"`
	IsComputeDraft bool            `json:"is_compute_draft,omitempty"`
	Blocked        *Response       `json:"-"`
}

// ModeLab reports whether the underlying document host is currently locked in Lab Mode.
func (s *Service) ModeLab() bool {
	return s.modeLab()
}

// DiskHash returns the current optimistic-concurrency hash of the active document.
func (s *Service) DiskHash() string {
	return s.diskHash()
}

// AlwaysAskEdit reports whether writes require explicit user approval.
func (s *Service) AlwaysAskEdit() bool {
	return s != nil && s.cfg.AlwaysAskEdit
}

// AutoApproveEdit reports whether writes may commit without interactive approval.
func (s *Service) AutoApproveEdit() bool {
	return s != nil && s.cfg.AutoApproveEdit && !s.cfg.AlwaysAskEdit
}

// DiagnoseCurrent returns live SciGraph / SCI-UNIT diagnostics for the active document.
func (s *Service) DiagnoseCurrent() []DiagnosticItem {
	if s == nil {
		return nil
	}
	_, doc, graph, _, err := s.readSourceAndDoc()
	if err != nil || doc == nil {
		return nil
	}
	return collectDiagnostics(doc, graph)
}

// PrepareAction validates and builds a previewable PreparedEdit for a mutating
// ACI action without writing to disk. For guard-blocked actions (e.g. ModeLab,
// LOCKED_RECORDED_DATA, PINNED_WELLS_LOCKED), pe.Blocked is populated.
func (s *Service) PrepareAction(ctx context.Context, action, argsJSON string) (*PreparedEdit, error) {
	if s == nil {
		return nil, fmt.Errorf("ACI service is nil")
	}
	switch action {
	case "prepare_solution", "calculate_seeding", "serial_dilution", "fit_standard_curve",
		"centrifuge", "group_mastermix", "reagent_budget", "aliquot_transfer":
		var probe struct {
			Commit bool `json:"commit"`
		}
		_ = json.Unmarshal([]byte(argsJSON), &probe)
		if probe.Commit && s.modeLab() {
			r := blockedResp(action, "MODE_BLOCKED", tx.ErrModeLabShield.Error(), "switch to Edit Mode before committing calculator modules; omit commit=true for a chat draft")
			return &PreparedEdit{Action: action, ArgsJSON: argsJSON, Blocked: &r}, nil
		}
		previewResp, err := s.runComputeDraftOnly(ctx, action, argsJSON)
		if err != nil {
			return nil, fmt.Errorf("[INVALID_ARGS] %w", err)
		}
		if !previewResp.OK || previewResp.Status == StatusDraftWaitingInput || previewResp.Status == StatusBlocked {
			return &PreparedEdit{Action: action, ArgsJSON: argsJSON, Blocked: &previewResp}, nil
		}
		expHash := s.diskHash()
		previewText := fmt.Sprintf("Commit %s calculator block to formal .md", action)
		if previewResp.DraftWidget != nil {
			if previewResp.DraftWidget.Title != "" {
				previewText = fmt.Sprintf("Commit calculator %q (%s)", previewResp.DraftWidget.Title, previewResp.DraftWidget.Component)
			}
			if previewResp.DraftWidget.AsterMLPreview != "" {
				previewText += "\n" + previewResp.DraftWidget.AsterMLPreview
			}
		}
		return &PreparedEdit{
			Action:         action,
			URI:            "asterml://current",
			ExpectedHash:   expHash,
			IdempotencyKey: newIdempotencyKey(action),
			DiffPreview:    previewText,
			ArgsJSON:       argsJSON,
			IsComputeDraft: true,
		}, nil
	}

	var expHash, idemKey string
	var ops []tx.EditOp
	var err error
	switch action {
	case "create_plate":
		var req CreatePlateReq
		if err = json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return nil, err
		}
		ops, _, _, err = s.buildCreatePlateOps(req)
		expHash, idemKey = req.ExpectedHash, req.IdemKey
	case "assign_samples":
		var req AssignSamplesReq
		if err = json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return nil, err
		}
		ops, err = s.buildAssignSamplesOps(req)
		expHash, idemKey = req.ExpectedHash, req.IdemKey
	case "insert_component":
		var req InsertComponentReq
		if err = json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return nil, err
		}
		ops, err = s.buildInsertComponentOps(req)
		expHash, idemKey = req.ExpectedHash, req.IdemKey
	case "update_component":
		var req UpdateComponentReq
		if err = json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return nil, err
		}
		ops, err = s.buildUpdateComponentOps(req)
		expHash, idemKey = req.ExpectedHash, req.IdemKey
	default:
		return nil, fmt.Errorf("unsupported ACI mutating action %q", action)
	}
	if err != nil {
		msg := err.Error()
		if strings.HasPrefix(msg, "LOCKED_RECORDED_DATA") || strings.HasPrefix(msg, "PINNED_WELLS_LOCKED") || strings.Contains(msg, tx.ErrModeLabShield.Error()) {
			r := blockedResp(action, "GUARDRAIL_BLOCKED", msg, "respect recorded-data locks, pinned wells, and ModeLab")
			return &PreparedEdit{Action: action, ArgsJSON: argsJSON, Blocked: &r}, nil
		}
		return nil, err
	}
	if expHash == "" {
		expHash = s.diskHash()
	}
	if idemKey == "" {
		idemKey = newIdempotencyKey(action)
	}
	diff, err := s.previewOps(expHash, ops)
	if err != nil {
		return nil, err
	}
	opsJSON, _ := json.Marshal(ops)
	return &PreparedEdit{
		Action:         action,
		URI:            "asterml://current",
		ExpectedHash:   expHash,
		IdempotencyKey: idemKey,
		DiffPreview:    diff,
		OpsJSON:        opsJSON,
		ArgsJSON:       argsJSON,
	}, nil
}

// CommitPreparedAction executes a previously prepared ACI edit or compute commit
// after approval (or auto-approval), attaching incremental SciGraph diagnostics.
func (s *Service) CommitPreparedAction(ctx context.Context, pe *PreparedEdit) (Response, error) {
	if s == nil || pe == nil {
		return Response{}, fmt.Errorf("missing prepared edit")
	}
	if pe.IsComputeDraft {
		return s.runComputeApproved(withApprovedCommit(ctx), pe.Action, pe.ArgsJSON)
	}
	var ops []tx.EditOp
	if err := json.Unmarshal(pe.OpsJSON, &ops); err != nil {
		return Response{}, err
	}
	res, err := s.commitOpsApproved(pe.ExpectedHash, pe.IdempotencyKey, ops)
	if err != nil {
		return Response{}, err
	}
	_, doc, graph, hash, _ := s.readSourceAndDoc()
	resultMap := map[string]any{"created_ids": res.CreatedIDs, "affected_ids": res.AffectedIDs}
	switch pe.Action {
	case "create_plate":
		var req CreatePlateReq
		_ = json.Unmarshal([]byte(pe.ArgsJSON), &req)
		resultMap["title"] = req.Title
		resultMap["format"] = req.Format
		resultMap["edge_blank"] = req.EdgeBlank
	case "assign_samples":
		var req AssignSamplesReq
		_ = json.Unmarshal([]byte(pe.ArgsJSON), &req)
		resultMap["plate_id"] = req.PlateID
		resultMap["wells"] = normWells(req.Wells)
	case "insert_component":
		var req InsertComponentReq
		_ = json.Unmarshal([]byte(pe.ArgsJSON), &req)
		resultMap["kind"] = req.Kind
	}
	return Response{
		OK:          true,
		Status:      StatusCommitted,
		Action:      pe.Action,
		Scope:       ScopeDocument,
		DocHash:     hash,
		ObjectRefs:  res.AffectedIDs,
		Result:      resultMap,
		Delta:       &DeltaSummary{CreatedIDs: res.CreatedIDs, AffectedIDs: res.AffectedIDs, DiffSummary: res.DiffSummary},
		Diagnostics: collectDiagnostics(doc, graph),
	}, nil
}

// RunComputeAction runs a Draft-first compute action directly (commit=false).
func (s *Service) RunComputeAction(ctx context.Context, action, argsJSON string) (Response, error) {
	return s.runComputeDraftOnly(ctx, action, argsJSON)
}

func (s *Service) runComputeDraftOnly(ctx context.Context, action, argsJSON string) (Response, error) {
	return s.runComputeInternal(ctx, action, argsJSON, true)
}

func (s *Service) runComputeApproved(ctx context.Context, action, argsJSON string) (Response, error) {
	return s.runComputeInternal(ctx, action, argsJSON, false)
}

func (s *Service) runComputeInternal(ctx context.Context, action, argsJSON string, forceDraft bool) (Response, error) {
	switch action {
	case "prepare_solution":
		var req PrepareSolutionReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.PrepareSolution(ctx, req), nil
	case "calculate_seeding":
		var req CalculateSeedingReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.CalculateSeeding(ctx, req), nil
	case "serial_dilution":
		var req SerialDilutionReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if strings.TrimSpace(req.DraftID) != "" && s.cfg.Drafts != nil {
			var raw map[string]json.RawMessage
			if json.Unmarshal([]byte(argsJSON), &raw) == nil {
				if _, hasIZ := raw["include_zero"]; !hasIZ {
					if prev, ok := s.cfg.Drafts.Get(strings.TrimSpace(req.DraftID)); ok && prev.Component == "SC-13" {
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
		if forceDraft {
			req.Commit = false
		}
		return s.SerialDilution(ctx, req), nil
	case "fit_standard_curve":
		var req FitStandardCurveReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.FitStandardCurve(ctx, req), nil
	case "centrifuge":
		var req CentrifugeReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.Centrifuge(ctx, req), nil
	case "group_mastermix":
		var req MasterMixReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.GroupMasterMix(ctx, req), nil
	case "reagent_budget":
		var req ReagentBudgetReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.ReagentBudget(ctx, req), nil
	case "aliquot_transfer":
		var req AliquotTransferReq
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return Response{}, err
		}
		if forceDraft {
			req.Commit = false
		}
		return s.AliquotTransfer(ctx, req), nil
	default:
		return Response{}, fmt.Errorf("unsupported compute action %q", action)
	}
}
