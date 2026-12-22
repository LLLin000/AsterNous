package aci

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// PlateGroupInput declares one logical experimental group for create_plate.
type PlateGroupInput struct {
	ID               string `json:"id,omitempty"`
	Name             string `json:"name"`
	Role             string `json:"role,omitempty"` // control | treatment | vehicle | blank | comparator | reference
	Condition        string `json:"condition,omitempty"`
	IndependentN     int    `json:"independent_n,omitempty"`
	TechnicalRepeats int    `json:"technical_repeats,omitempty"`
	WellsNeeded      int    `json:"wells_needed,omitempty"`
}

// CreatePlateReq creates a microplate/dish/rack_1d/cohort container and
// optionally creates groups + deterministic row/col well layout with Wave-1
// per-well biological sample IDs, technical replicate numbers, and edge_pbs roles.
type CreatePlateReq struct {
	Title         string            `json:"title,omitempty"`
	Format        int               `json:"format,omitempty"` // 4, 6, 12, 24, 48, 96, 384
	Topology      string            `json:"topology,omitempty"` // plate | dish | rack_1d | cohort
	Direction     string            `json:"direction,omitempty"` // row | col
	EdgeBlank     bool              `json:"edge_blank,omitempty"`
	SampleLinkage string            `json:"sample_linkage,omitempty"` // "" | shared_units | independent_units
	StepID        string            `json:"step_id,omitempty"`
	Groups        []PlateGroupInput `json:"groups,omitempty"`
	ExpectedHash  string            `json:"expected_hash,omitempty"`
	IdemKey       string            `json:"idempotency_key,omitempty"`
}

// AssignSamplesReq creates/updates a group and assigns wells on an existing plate.
type AssignSamplesReq struct {
	PlateID          string            `json:"plate_id"`
	GroupID          string            `json:"group_id,omitempty"`
	GroupName        string            `json:"group_name,omitempty"`
	GroupRole        string            `json:"group_role,omitempty"`
	Condition        string            `json:"condition,omitempty"`
	IndependentN     int               `json:"independent_n,omitempty"`
	TechnicalRepeats int               `json:"technical_repeats,omitempty"`
	Wells            []string          `json:"wells"`
	Role             string            `json:"role,omitempty"` // sample | blank | vehicle | positive_control | negative_control | standard | ntc | edge_pbs
	SampleID         string            `json:"sample_id,omitempty"`
	Samples          map[string]string `json:"samples,omitempty"`
	Replicates       map[string]int    `json:"replicates,omitempty"`
	PinnedWells      []string          `json:"pinned_wells,omitempty"`
	SampleLinkage    string            `json:"sample_linkage,omitempty"`
	Factors          map[string]string `json:"factors,omitempty"`
	ExpectedHash     string            `json:"expected_hash,omitempty"`
	IdemKey          string            `json:"idempotency_key,omitempty"`
}

func (s *Service) buildCreatePlateOps(req CreatePlateReq) ([]tx.EditOp, *asterdoc.PlateLayoutPlan, []string, error) {
	if s.modeLab() {
		return nil, nil, nil, tx.ErrModeLabShield
	}
	_, doc, graph, _, err := s.readSourceAndDoc()
	if err != nil && doc == nil {
		return nil, nil, nil, err
	}

	topo := strings.TrimSpace(req.Topology)
	if topo == "" {
		topo = "plate"
	}
	fmtVal := req.Format
	if fmtVal <= 0 {
		switch topo {
		case "dish":
			fmtVal = 4
		case "rack_1d":
			fmtVal = 10
		default:
			fmtVal = 96
		}
	}

	ops := make([]tx.EditOp, 0, len(req.Groups)*2+2)
	plateRef := "new_plate"
	plateArgs := map[string]any{
		"format":   fmtVal,
		"topology": topo,
	}
	if strings.TrimSpace(req.Title) != "" {
		plateArgs["title"] = strings.TrimSpace(req.Title)
	}
	if resolvedStep := resolveStepContainerID(doc, graph, req.StepID); resolvedStep != "" {
		plateArgs["step_id"] = resolvedStep
	}
	ops = append(ops, tx.EditOp{
		CommandID: "plate.create",
		ClientRef: plateRef,
		Args:      plateArgs,
	})

	var plan *asterdoc.PlateLayoutPlan
	var groupRefs []string
	if len(req.Groups) > 0 && topo == "plate" {
		// Create groups in group_table (or reuse existing matching group IDs).
		existingByID := map[string]asterdoc.GroupInfo{}
		existingByName := map[string]asterdoc.GroupInfo{}
		for _, g := range doc.GroupList() {
			existingByID[strings.ToLower(g.ID)] = g
			existingByName[strings.ToLower(g.Name)] = g
		}

		specs := make([]asterdoc.PlateLayoutGroupSpec, 0, len(req.Groups))
		refByKey := map[string]string{}
		groupByKey := map[string]PlateGroupInput{}
		samplePrefixByKey := map[string]string{}
		for i, g := range req.Groups {
			name := strings.TrimSpace(g.Name)
			if name == "" {
				name = strings.TrimSpace(g.ID)
			}
			if name == "" {
				return nil, nil, nil, fmt.Errorf("group[%d] requires name or id", i)
			}
			wellsNeed := g.WellsNeeded
			if wellsNeed <= 0 {
				if g.IndependentN > 0 && g.TechnicalRepeats > 0 {
					wellsNeed = g.IndependentN * g.TechnicalRepeats
				} else if g.IndependentN > 0 {
					wellsNeed = g.IndependentN
				} else if g.TechnicalRepeats > 0 {
					wellsNeed = g.TechnicalRepeats
				} else {
					wellsNeed = 3
				}
			}
			role := strings.TrimSpace(g.Role)

			var groupIDRef string
			if ex, ok := existingByID[strings.ToLower(g.ID)]; ok && g.ID != "" {
				groupIDRef = ex.ID
			} else if ex, ok := existingByName[strings.ToLower(name)]; ok {
				groupIDRef = ex.ID
			} else {
				cRef := fmt.Sprintf("grp_%d", i)
				gArgs := map[string]any{"name": name}
				if role != "" {
					gArgs["role"] = role
				}
				if strings.TrimSpace(g.Condition) != "" {
					gArgs["condition"] = strings.TrimSpace(g.Condition)
				}
				if g.IndependentN > 0 {
					gArgs["independent_n"] = g.IndependentN
				}
				if g.TechnicalRepeats > 0 {
					gArgs["technical_repeats"] = g.TechnicalRepeats
				}
				ops = append(ops, tx.EditOp{
					CommandID: "group.create",
					ClientRef: cRef,
					Args:      gArgs,
				})
				groupIDRef = "$ref:" + cRef
			}
			groupRefs = append(groupRefs, groupIDRef)
			specKey := fmt.Sprintf("g%d", i)
			refByKey[specKey] = groupIDRef
			groupByKey[specKey] = g
			samplePrefixByKey[specKey] = slugSamplePrefix(firstNonEmptyStr(g.ID, name), specKey)
			specs = append(specs, asterdoc.PlateLayoutGroupSpec{
				ID:         specKey,
				Name:       name,
				Role:       role,
				Replicates: wellsNeed,
			})
		}

		// Reserve outer perimeter via ComputePlateLayout(BlankGroupID: "") matching
		// native RelayoutExistingPlate: outer perimeter gets roles[w]="blank" with NO
		// fake blank group in group_table or plate.groups so assay group blank subtraction
		// never pulls in outer PBS anti-evaporation wells.
		dir := asterdoc.LayoutRowMajor
		if strings.EqualFold(strings.TrimSpace(req.Direction), "col") {
			dir = asterdoc.LayoutColMajor
		}
		computed := asterdoc.ComputePlateLayout(asterdoc.PlateLayoutSpec{
			Format:    fmtVal,
			Groups:    specs,
			Direction: dir,
			EdgeBlank: req.EdgeBlank,
		})
		plan = &computed
		if len(computed.Plates) > 0 {
			unitIdxOffsetByKey := map[string]int{}
			for pIdx, pr := range computed.Plates {
				targetPlateRef := "$ref:" + plateRef
				if pIdx > 0 {
					extraRef := fmt.Sprintf("new_plate_%d", pIdx+1)
					ops = append(ops, tx.EditOp{
						CommandID: "plate.create",
						ClientRef: extraRef,
						Args: map[string]any{
							"title":    fmt.Sprintf("%s (Plate %d)", firstNonEmptyStr(req.Title, "Plate"), pIdx+1),
							"format":   fmtVal,
							"topology": topo,
						},
					})
					targetPlateRef = "$ref:" + extraRef
				}
				keys := make([]string, 0, len(pr.Groups))
				for k := range pr.Groups {
					keys = append(keys, k)
				}
				sort.Strings(keys)

				rolesMap := map[string]any{}
				for w, r := range pr.Roles {
					if r != "" {
						rolesMap[strings.ToUpper(strings.TrimSpace(w))] = r
					}
				}
				samplesMap := map[string]any{}
				replicatesMap := map[string]any{}

				for _, k := range keys {
					wells := pr.Groups[k]
					if len(wells) == 0 {
						continue
					}
					gidRef := refByKey[k]
					if gidRef == "" {
						gidRef = k
					}
					gSpec := groupByKey[k]
					wellRole := "sample"
					if strings.EqualFold(pr.Roles[wells[0]], "blank") || strings.EqualFold(gSpec.Role, "blank") {
						wellRole = "blank"
					}
					ops = append(ops, tx.EditOp{
						CommandID: "plate.assign_wells",
						Args: map[string]any{
							"plate_id": targetPlateRef,
							"group_id": gidRef,
							"wells":    wells,
							"role":     wellRole,
						},
					})

					// Build explicit Wave-1 biological SampleID + technical replicate mapping per well.
					techRep := gSpec.TechnicalRepeats
					if techRep <= 0 {
						if gSpec.IndependentN > 0 && len(wells)%gSpec.IndependentN == 0 {
							techRep = len(wells) / gSpec.IndependentN
						} else {
							techRep = 1
						}
					}
					prefix := samplePrefixByKey[k]
					baseUnit := unitIdxOffsetByKey[k]
					for i, rawW := range wells {
						nw := strings.ToUpper(strings.TrimSpace(rawW))
						rolesMap[nw] = wellRole
						if wellRole != "blank" {
							unitNum := baseUnit + (i / techRep) + 1
							repNum := (i % techRep) + 1
							samplesMap[nw] = fmt.Sprintf("%s-%d", prefix, unitNum)
							replicatesMap[nw] = repNum
						}
					}
					unitIdxOffsetByKey[k] = baseUnit + (len(wells)+techRep-1)/techRep
				}

				updateProps := map[string]any{}
				if len(rolesMap) > 0 {
					updateProps["roles"] = rolesMap
				}
				if len(samplesMap) > 0 {
					updateProps["samples"] = samplesMap
				}
				if len(replicatesMap) > 0 {
					updateProps["replicates"] = replicatesMap
				}
				linkage := strings.TrimSpace(req.SampleLinkage)
				if linkage == "" && len(computed.Plates) > 1 {
					linkage = "independent_units"
				}
				if linkage != "" {
					updateProps["sample_linkage"] = linkage
				}
				if len(updateProps) > 0 {
					ops = append(ops, tx.EditOp{
						CommandID: "block.update",
						Args: map[string]any{
							"module_id": targetPlateRef,
							"props":     updateProps,
						},
					})
				}
			}
		}
	}

	return ops, plan, groupRefs, nil
}

// CreatePlate executes create_plate directly (when called programmatically or after approval).
func (s *Service) CreatePlate(_ context.Context, req CreatePlateReq) Response {
	ops, plan, _, err := s.buildCreatePlateOps(req)
	if err != nil {
		if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
			return blockedResp("create_plate", "MODE_BLOCKED", err.Error(), "switch from Lab Mode to Edit Mode before creating plates")
		}
		return errorResp("create_plate", "INVALID_ARGS", err.Error(), "check format/groups/topology")
	}
	res, err := s.commitOps(req.ExpectedHash, req.IdemKey, ops)
	if err != nil {
		return errorResp("create_plate", "COMMIT_FAILED", err.Error(), "re-read workspace and retry")
	}
	_, doc, graph, hash, _ := s.readSourceAndDoc()
	refs := make([]string, 0, len(res.AffectedIDs))
	refs = append(refs, res.AffectedIDs...)
	payload := map[string]any{
		"created_ids": res.CreatedIDs,
	}
	if plan != nil {
		payload["layout_plan"] = map[string]any{
			"plates_count":     len(plan.Plates),
			"usable_per_plate": plan.UsablePerPlate,
			"total_samples":    plan.TotalSamples,
			"edge_blank_used":  plan.EdgeBlankUsed,
			"note":             plan.Note,
		}
	}
	return Response{
		OK:         true,
		Status:     StatusCommitted,
		Action:     "create_plate",
		Scope:      ScopeDocument,
		DocHash:    hash,
		ObjectRefs: refs,
		Result:     payload,
		Delta: &DeltaSummary{
			CreatedIDs:  res.CreatedIDs,
			AffectedIDs: res.AffectedIDs,
			DiffSummary: res.DiffSummary,
		},
		Diagnostics: collectDiagnostics(doc, graph),
	}
}

func (s *Service) buildAssignSamplesOps(req AssignSamplesReq) ([]tx.EditOp, error) {
	if s.modeLab() {
		return nil, tx.ErrModeLabShield
	}
	if strings.TrimSpace(req.PlateID) == "" {
		return nil, fmt.Errorf("plate_id is required")
	}
	wells := normWells(req.Wells)
	if len(wells) == 0 {
		return nil, fmt.Errorf("wells must be non-empty")
	}
	_, doc, _, _, err := s.readSourceAndDoc()
	if err != nil && doc == nil {
		return nil, err
	}

	_, plate := findPlateModule(doc, req.PlateID)
	if plate == nil {
		return nil, fmt.Errorf("plate %q not found", req.PlateID)
	}

	// Guard 1: PlateHasRecordedData lock.
	// Excluded wells, well-linked data_table readouts, or attachment grids lock
	// the whole plate. If a plate only carries design-time sample IDs (no excluded
	// wells or recorded readouts/images), allow assigning unoccupied wells while
	// still blocking any attempt to overwrite wells that already hold a sample ID.
	if hasRec, reason := asterdoc.PlateHasRecordedData(doc, plate); hasRec {
		isSampleLabelOnly := strings.Contains(reason, "样本编号") && len(plate.ExcludedWells) == 0 && !plateHasExternalRecords(doc, plate.ID)
		if !isSampleLabelOnly {
			return nil, fmt.Errorf("LOCKED_RECORDED_DATA: plate %s is locked because %s; create a new plate instead of reassigning recorded wells", plate.ID, reason)
		}
		existingWG := plate.WellGroups()
		for _, w := range wells {
			if strings.TrimSpace(plate.Samples[w]) != "" || strings.TrimSpace(existingWG[w]) != "" {
				return nil, fmt.Errorf("LOCKED_RECORDED_DATA: well %s on %s already has a recorded sample assignment; create a new plate instead of overwriting it", w, plate.ID)
			}
		}
	}

	// Guard 2: PinnedWells protection (cannot reassign pinned wells).
	pinnedSet := map[string]bool{}
	for _, pw := range plate.PinnedWells {
		pinnedSet[strings.ToUpper(strings.TrimSpace(pw))] = true
	}
	var hitPins []string
	for _, w := range wells {
		if pinnedSet[w] {
			hitPins = append(hitPins, w)
		}
	}
	if len(hitPins) > 0 {
		return nil, fmt.Errorf("PINNED_WELLS_LOCKED: wells [%s] on %s are pinned and cannot be reassigned", strings.Join(hitPins, ", "), plate.ID)
	}

	var ops []tx.EditOp
	groupID := strings.TrimSpace(req.GroupID)
	if groupID == "" {
		groupName := strings.TrimSpace(req.GroupName)
		if groupName == "" {
			return nil, fmt.Errorf("group_id or group_name is required")
		}
		for _, g := range doc.GroupList() {
			if strings.EqualFold(g.Name, groupName) || strings.EqualFold(g.ID, groupName) {
				groupID = g.ID
				break
			}
		}
		if groupID == "" {
			gArgs := map[string]any{"name": groupName}
			if strings.TrimSpace(req.GroupRole) != "" {
				gArgs["role"] = strings.TrimSpace(req.GroupRole)
			}
			if strings.TrimSpace(req.Condition) != "" {
				gArgs["condition"] = strings.TrimSpace(req.Condition)
			}
			if req.IndependentN > 0 {
				gArgs["independent_n"] = req.IndependentN
			}
			if req.TechnicalRepeats > 0 {
				gArgs["technical_repeats"] = req.TechnicalRepeats
			}
			ops = append(ops, tx.EditOp{
				CommandID: "group.create",
				ClientRef: "new_group",
				Args:      gArgs,
			})
			groupID = "$ref:new_group"
		}
	}

	assignArgs := map[string]any{
		"plate_id": plate.ID,
		"group_id": groupID,
		"wells":    wells,
	}
	if strings.TrimSpace(req.Role) != "" {
		assignArgs["role"] = strings.TrimSpace(req.Role)
	}
	if strings.TrimSpace(req.SampleID) != "" {
		assignArgs["sample_id"] = strings.TrimSpace(req.SampleID)
	}
	if len(req.Factors) > 0 {
		fac := map[string]any{}
		for k, v := range req.Factors {
			fac[k] = v
		}
		assignArgs["factors"] = fac
	}
	ops = append(ops, tx.EditOp{
		CommandID: "plate.assign_wells",
		Args:      assignArgs,
	})

	// Wave-1 explicit samples, replicates, pinned_wells, and sample_linkage updates.
	updateProps := map[string]any{}
	if len(req.Samples) > 0 || len(req.Replicates) > 0 || (req.IndependentN > 0 && req.TechnicalRepeats > 0) {
		samplesMap := map[string]any{}
		for w, sid := range plate.Samples {
			samplesMap[w] = sid
		}
		repsMap := map[string]any{}
		for w, rv := range plate.Replicates {
			repsMap[w] = rv
		}
		if len(req.Samples) > 0 {
			for w, sid := range req.Samples {
				samplesMap[strings.ToUpper(strings.TrimSpace(w))] = strings.TrimSpace(sid)
			}
		} else if req.IndependentN > 0 && req.TechnicalRepeats > 0 {
			prefix := slugSamplePrefix(firstNonEmptyStr(req.GroupName, groupID), "s")
			for i, w := range wells {
				unitNum := (i / req.TechnicalRepeats) + 1
				repNum := (i % req.TechnicalRepeats) + 1
				samplesMap[w] = fmt.Sprintf("%s-%d", prefix, unitNum)
				repsMap[w] = repNum
			}
		}
		if len(req.Replicates) > 0 {
			for w, rv := range req.Replicates {
				repsMap[strings.ToUpper(strings.TrimSpace(w))] = rv
			}
		}
		if len(samplesMap) > 0 {
			updateProps["samples"] = samplesMap
		}
		if len(repsMap) > 0 {
			updateProps["replicates"] = repsMap
		}
	}
	if len(req.PinnedWells) > 0 {
		pinned := normWells(append(append([]string(nil), plate.PinnedWells...), req.PinnedWells...))
		updateProps["pinned_wells"] = pinned
	}
	if strings.TrimSpace(req.SampleLinkage) != "" {
		updateProps["sample_linkage"] = strings.TrimSpace(req.SampleLinkage)
	}
	if len(updateProps) > 0 {
		ops = append(ops, tx.EditOp{
			CommandID: "block.update",
			Args: map[string]any{
				"module_id": plate.ID,
				"props":     updateProps,
			},
		})
	}
	return ops, nil
}

func slugSamplePrefix(raw, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == '-' || r == '_' || r == ' ' {
			if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
				b.WriteByte('-')
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if s == "" {
		return fallback
	}
	return s
}

func plateHasExternalRecords(doc *asterdoc.Document, plateID string) bool {
	if doc == nil {
		return false
	}
	mods := flattenModules(doc.Modules)
	plateCount := 0
	for _, m := range mods {
		if m.Kind == "plate" {
			plateCount++
		}
	}
	for _, m := range mods {
		switch m.Kind {
		case "data_table":
			ref := strings.TrimSpace(firstNonEmptyStr(fmtString(m.Data["container_ref"]), fmtString(m.Data["plate_id"])))
			if ref != "" {
				if ref != plateID {
					continue
				}
			} else if plateCount != 1 {
				continue
			}
			if rows, ok := m.Data["rows"].([]any); ok {
				for _, r := range rows {
					if rm, ok := r.(map[string]any); ok {
						if firstNonEmptyStr(fmtString(rm["well"]), fmtString(rm["well_id"])) != "" {
							return true
						}
					}
				}
			}
		case "attachment":
			if fmtString(m.Data["container_ref"]) == plateID {
				if items, ok := m.Data["items"].([]any); ok && len(items) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// AssignSamples executes assign_samples with full recorded-data & pinned-well protection.
func (s *Service) AssignSamples(_ context.Context, req AssignSamplesReq) Response {
	ops, err := s.buildAssignSamplesOps(req)
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, tx.ErrModeLabShield.Error()):
			return blockedResp("assign_samples", "MODE_BLOCKED", msg, "switch to Edit Mode before modifying plate assignments")
		case strings.HasPrefix(msg, "LOCKED_RECORDED_DATA"):
			return blockedResp("assign_samples", "LOCKED_RECORDED_DATA", msg, "do not overwrite recorded plates; create a new plate instead")
		case strings.HasPrefix(msg, "PINNED_WELLS_LOCKED"):
			return blockedResp("assign_samples", "PINNED_WELLS_LOCKED", msg, "unpin wells explicitly or assign to non-pinned wells")
		default:
			return errorResp("assign_samples", "INVALID_ARGS", msg, "verify plate_id, group_id/group_name, and valid well coordinates")
		}
	}
	res, err := s.commitOps(req.ExpectedHash, req.IdemKey, ops)
	if err != nil {
		return errorResp("assign_samples", "COMMIT_FAILED", err.Error(), "inspect object and retry with current doc_hash")
	}
	_, doc, graph, hash, _ := s.readSourceAndDoc()
	return Response{
		OK:         true,
		Status:     StatusCommitted,
		Action:     "assign_samples",
		Scope:      ScopeDocument,
		DocHash:    hash,
		ObjectRefs: res.AffectedIDs,
		Result:     map[string]any{"plate_id": req.PlateID, "wells": normWells(req.Wells)},
		Delta: &DeltaSummary{
			CreatedIDs:  res.CreatedIDs,
			AffectedIDs: res.AffectedIDs,
			DiffSummary: res.DiffSummary,
		},
		Diagnostics: collectDiagnostics(doc, graph),
	}
}
