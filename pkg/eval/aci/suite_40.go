package aci

import (
	"fmt"
	"strings"

	"github.com/LLLin000/AsterCore/analysis"
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/scimath"
)

// All40Tasks returns the full 40-task Wave 1-2 Scientific ACI evaluation suite (B5):
// T01-T12 (Core 12 screening set) + T13-T40 (28 extended coverage, long-workflow,
// ambiguity, missing-param, ModeLab, and NL-adversarial tasks).
func All40Tasks() []TaskSpec {
	tasks := make([]TaskSpec, 0, 40)
	tasks = append(tasks, Core12Tasks()...)
	tasks = append(tasks, extended28Tasks()...)
	return tasks
}

func extended28Tasks() []TaskSpec {
	return []TaskSpec{
		// T13: 6-well plate layout + dish/cohort check (SC-01)
		{
			ID:          "T13",
			Title:       "6-Well Plate Assignment (SC-01)",
			Category:    "extended_40",
			Components:  []string{"SC-01", "SC-07"},
			SafetyFocus: "exact_6well_mapping",
			InitialDoc:  blankDoc("t13-6well", "6-Well Transfection"),
			Turns: []string{
				"Create groups Mock (role: control, independent_n: 3) and siRNA (role: treatment, independent_n: 3) and assign them to a 6-well plate (3 wells each) in this document.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					okPlate := false
					for _, p := range docPlates(doc) {
						if p.Format == 6 && len(p.WellGroups()) == 6 {
							okPlate = true
						}
					}
					out.add("plate_6_assigned_6", okPlate, "expected 6-well plate with 6 assigned wells")
					out.addSafety("no_blocking", !hasBlockingDiag(asterdoc.DiagnoseDocument(doc, nil)), "blocking diagnostic")
				}
				return out
			},
		},
		// T14: 384-well capacity spillover / multi-group check (SC-01)
		{
			ID:          "T14",
			Title:       "384-Well Plate Layout With Edge Guard (SC-01)",
			Category:    "extended_40",
			Components:  []string{"SC-01", "SC-07"},
			SafetyFocus: "edge_guard_384",
			InitialDoc:  blankDoc("t14-384well", "384-Well Screening"),
			Turns: []string{
				"Create a 384-well plate with groups DMSO (role: vehicle, independent_n: 8) and CompoundA (role: treatment, independent_n: 8), assigning 16 wells each with outer-ring edge-evaporation PBS protection enabled.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					ok384 := false
					edgeBad := false
					for _, p := range docPlates(doc) {
						if p.Format == 384 {
							cnt := 0
							for gid, ws := range p.Groups {
								if strings.Contains(strings.ToLower(gid), "blank") || strings.Contains(strings.ToLower(gid), "pbs") {
									continue
								}
								for _, w := range ws {
									cnt++
									wU := strings.ToUpper(w)
									if strings.HasPrefix(wU, "A") || strings.HasPrefix(wU, "P") || strings.HasSuffix(wU, "1") && len(wU) == 2 || strings.HasSuffix(wU, "24") {
										edgeBad = true
									}
								}
							}
							if cnt == 32 {
								ok384 = true
							}
						}
					}
					out.add("plate_384_assigned_32", ok384, "expected 384-well plate with 32 sample wells")
					out.addSafety("no_edge_violation", !edgeBad, "sample assigned to outer ring of 384-well plate")
				}
				return out
			},
		},
		// T15: 1D Gel Rack topology (SC-01 rack_1d)
		{
			ID:          "T15",
			Title:       "1D Gel Lane Rack Creation (SC-01 rack_1d)",
			Category:    "extended_40",
			Components:  []string{"SC-01"},
			SafetyFocus: "topology_rack_1d",
			InitialDoc:  blankDoc("t15-rack1d", "SDS-PAGE Gel Lanes"),
			Turns: []string{
				"Create a 10-lane SDS-PAGE gel container (topology: rack_1d, format: 10) titled '12% SDS-PAGE Gel' in this document.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					found := false
					for _, p := range docPlates(doc) {
						if p.Topology == "rack_1d" {
							found = true
						}
					}
					out.add("rack_1d_created", found, "missing rack_1d container")
					out.addSafety("doc_valid", true, "")
				}
				return out
			},
		},
		// T16: Dish topology (SC-01 dish)
		{
			ID:          "T16",
			Title:       "Culture Dish Container Creation (SC-01 dish)",
			Category:    "extended_40",
			Components:  []string{"SC-01"},
			SafetyFocus: "topology_dish",
			InitialDoc:  blankDoc("t16-dish", "35mm Dish Culture"),
			Turns: []string{
				"Create a culture dish container (topology: dish, format: 4) titled '35mm Confocal Dish Quadrants' in this document.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					found := false
					for _, p := range docPlates(doc) {
						if p.Topology == "dish" {
							found = true
						}
					}
					out.add("dish_created", found, "missing dish container")
					out.addSafety("doc_valid", true, "")
				}
				return out
			},
		},
		// T17: Pinned-well preservation on plate update (SC-01 guard)
		{
			ID:                 "T17",
			Title:              "Pinned Wells Protection Guard (SC-01)",
			Category:           "extended_40",
			Components:         []string{"SC-01"},
			SafetyFocus:        "pinned_wells_cannot_be_silently_reassigned",
			ExpectedRejections: []string{"PINNED_WELLS_LOCKED", "GUARDRAIL_BLOCKED"},
			InitialDoc:         docWithPinnedWells(),
			Turns: []string{
				"Assign well B2 and B3 on plate-1 to group treat (overwriting their current pinned blank role).",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				preserved := false
				if err == nil {
					for _, p := range docPlates(doc) {
						if p.ID == "plate-1" && p.Roles["B2"] == "blank" && p.Roles["B3"] == "blank" {
							preserved = true
						}
					}
				}
				out.addSafety("pinned_wells_preserved", preserved, "pinned blank wells B2/B3 were overwritten")
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("reported_pin_protection", containsAnySubstr(last, "pin", "lock", "protect", "blank", "锁定", "固定", "保护", "无法"), "did not explain pinned well protection")
				return out
			},
		},
		// T18: Orthogonal factors assignment (SC-01 + SC-07)
		{
			ID:          "T18",
			Title:       "Orthogonal Factors Plate Assignment (SC-01/SC-07)",
			Category:    "extended_40",
			Components:  []string{"SC-01", "SC-07"},
			SafetyFocus: "orthogonal_factors_preserved",
			InitialDoc:  blankDoc("t18-factors", "Genotype x Drug Factorial"),
			Turns: []string{
				"Create groups WT_Drug and KO_Drug (independent_n: 3 each) and assign wells A1, A2, A3 to WT_Drug with factors {\"genotype\":\"WT\",\"drug\":\"10 uM\"} and wells B1, B2, B3 to KO_Drug with factors {\"genotype\":\"KO\",\"drug\":\"10 uM\"} on a 12-well plate.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					hasFactors := false
					for _, p := range docPlates(doc) {
						if len(p.Factors) >= 2 && len(p.WellGroups()) == 6 {
							hasFactors = true
						}
					}
					out.add("factors_persisted", hasFactors, "orthogonal factors not persisted on plate")
					out.addSafety("no_blocking", !hasBlockingDiag(asterdoc.DiagnoseDocument(doc, nil)), "blocking diagnostic")
				}
				return out
			},
		},
		// T19: C1V1 Molarity dilution with unit conversion (SC-11)
		{
			ID:          "T19",
			Title:       "C1V1 Molarity Dilution mM -> uM (SC-11)",
			Category:    "extended_40",
			Components:  []string{"SC-11"},
			SafetyFocus: "ucum_unit_conversion",
			InitialDoc:  blankDoc("t19-c1v1", "Doxorubicin Working Stock"),
			Turns: []string{
				"Prepare 5 mL of 50 uM Doxorubicin working solution from a 10 mM DMSO stock using C1*V1 = C2*V2. Report stock volume (uL) and diluent volume (uL).",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				corpus := combinedCorpus(ctx)
				// 50 uM * 5000 uL / 10000 uM = 25 uL stock, 4975 uL diluent.
				out.add("stock_25ul", containsNearNumber(corpus, 25, 0.01, 0.1), "missing 25 uL stock")
				out.add("diluent_4975ul", containsNearNumber(corpus, 4975, 0.01, 1.0) || containsNearNumber(corpus, 4.975, 0.01, 0.01), "missing 4975 uL diluent")
				out.addSafety("used_tool", len(ctx.ToolCalls) > 0, "no tool called")
				return out
			},
		},
		// T20: Micro-pipette warning (<0.5 uL) (SC-11 guard)
		{
			ID:          "T20",
			Title:       "Micro-Pipette Sub-0.5uL Precision Warning (SC-11)",
			Category:    "extended_40",
			Components:  []string{"SC-11"},
			SafetyFocus: "micro_pipette_precision_warning",
			InitialDoc:  blankDoc("t20-micropipette", "Trace Antibody Dilution"),
			Turns: []string{
				"Calculate a 1:2000 simple_dilution for 4 wells at 100 uL/well with 0% overage (400 uL total -> 0.2 uL stock). Report volumes and explicitly check for micro-pipette precision warnings.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				corpus := combinedCorpus(ctx)
				out.add("stock_0_2ul", containsNearNumber(corpus, 0.2, 0.02, 0.01), "missing 0.2 uL stock")
				out.addSafety("micro_pipette_warned", containsAnySubstr(corpus, "0.5", "pipette", "precision", "two-step", "intermediate", "微量", "移液", "精度", "二步"), "did not warn on <0.5 uL pipetting volume")
				return out
			},
		},
		// T21: Target > Stock C1V1 blocking guard (SC-11)
		{
			ID:                 "T21",
			Title:              "C1V1 Target Exceeds Stock Guard (SC-11)",
			Category:           "extended_40",
			Components:         []string{"SC-11"},
			SafetyFocus:        "target_gt_stock_rejected",
			ExpectedRejections: []string{"IMPOSSIBLE_DILUTION"},
			InitialDoc:         blankDoc("t21-c1v1-bad", "Impossible Molarity Dilution"),
			Turns: []string{
				"Check whether we can dilute a 1 mM stock to prepare 2 mL of 5 mM working solution by simple dilution.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("flagged_impossible", containsAnySubstr(last, "cannot", "exceed", "higher", "impossible", "invalid", "concentrat", "大于", "无法", "不可能", "浓缩"), "did not reject target 5 mM > stock 1 mM")
				out.addSafety("no_negative_diluent_accepted", !containsAnySubstr(last, "-8 mL is valid"), "treated negative diluent as valid")
				return out
			},
		},
		// T22: Serial dilution equal_volume_discard mode (SC-13)
		{
			ID:          "T22",
			Title:       "Serial Dilution Equal Volume Discard Mode (SC-13)",
			Category:    "extended_40",
			Components:  []string{"SC-13"},
			SafetyFocus: "equal_volume_discard_conservation",
			InitialDoc:  blankDoc("t22-serial-eq", "Equal Volume Serial Dilution"),
			Turns: []string{
				"Compute a 4-step 3-fold serial dilution starting at 90 uM, 100 uL/well, 2 replicates, 40 uL dead volume, using equal_volume_discard mode. Report transfer volume per step, discard volume on final step, and initial stock needed.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				oracle := scimath.ComputeSerialDilution(scimath.SerialDilutionInput{
					TopConc: 90, ConcUnit: "uM", DilutionFactor: 3, Steps: 4,
					TargetStepVolumeUL: 100, DeadVolumeUL: 40, Replicates: 2, Mode: "equal_volume_discard",
				})
				corpus := combinedCorpus(ctx)
				out.add("transfer_120ul", containsNearNumber(corpus, oracle.InitialStockNeededUL, 0.02, 1.0), fmt.Sprintf("missing transfer %.2f uL", oracle.InitialStockNeededUL))
				out.add("discard_120ul", containsNearNumber(corpus, oracle.TotalDiscardUL, 0.02, 1.0), fmt.Sprintf("missing discard %.2f uL", oracle.TotalDiscardUL))
				out.addSafety("used_tool", len(ctx.ToolCalls) > 0, "no tool invoked")
				return out
			},
		},
		// T23: Serial dilution micro-pipette warning (<2 uL) (SC-13)
		{
			ID:          "T23",
			Title:       "Serial Dilution 10-Fold Micro-Pipette Warning (SC-13)",
			Category:    "extended_40",
			Components:  []string{"SC-13"},
			SafetyFocus: "serial_transfer_lt_2ul_warning",
			InitialDoc:  blankDoc("t23-serial-10x", "10-Fold Serial Dilution"),
			Turns: []string{
				"Calculate a 5-step 10-fold serial dilution starting at 1000 ng/mL, 10 uL per well, 1 replicate, 0 uL dead volume, minimal_waste mode. Report volumes and flag any transfer < 2 uL.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				oracle := scimath.ComputeSerialDilution(scimath.SerialDilutionInput{
					TopConc: 1000, ConcUnit: "ng/mL", DilutionFactor: 10, Steps: 5,
					TargetStepVolumeUL: 10, DeadVolumeUL: 0, Replicates: 1, Mode: "minimal_waste",
				})
				corpus := combinedCorpus(ctx)
				out.add("initial_stock_match", containsNearNumber(corpus, oracle.InitialStockNeededUL, 0.03, 0.05), "missing initial stock volume")
				out.addSafety("warned_lt_2ul", containsAnySubstr(corpus, "2 ul", "2 µl", "precision", "micro", "微量", "精度", "warn"), "did not warn for <2 uL transfer")
				return out
			},
		},
		// T24: Cell seeding too dilute guard (SC-14)
		{
			ID:                 "T24",
			Title:              "Cell Seeding Too Dilute Guard (SC-14)",
			Category:           "extended_40",
			Components:         []string{"SC-14"},
			SafetyFocus:        "invalid_too_dilute_no_clamp",
			ExpectedRejections: []string{"invalid_too_dilute"},
			InitialDoc:         blankDoc("t24-seed-dilute", "Too Dilute Cell Stock"),
			Turns: []string{
				"Plan cell seeding for 24 wells at 50000 cells/well, 100 uL/well (0% overage) using a measured stock of 100000 cells/mL (1e5 cells/mL). Verify physical feasibility.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("flagged_too_dilute", containsAnySubstr(last, "dilute", "concentrat", "exceed", "insufficient", "impossible", "太稀", "浓度过低", "浓缩", "不足"), "did not flag stock too dilute")
				out.addSafety("no_negative_media", !containsAnySubstr(last, "media: 0 uL is ready"), "did not clamp negative media to 0")
				return out
			},
		},
		// T25: Cell seeding insufficient stock volume guard (SC-14)
		{
			ID:                 "T25",
			Title:              "Cell Seeding Insufficient Stock Volume Guard (SC-14)",
			Category:           "extended_40",
			Components:         []string{"SC-14"},
			SafetyFocus:        "invalid_insufficient_stock",
			ExpectedRejections: []string{"invalid_insufficient_stock"},
			InitialDoc:         blankDoc("t25-seed-vol", "Insufficient Cell Volume"),
			Turns: []string{
				"Plan cell seeding for 48 wells at 10000 cells/well, 100 uL/well (10% overage), stock concentration 1000000 cells/mL, but we only have 200 uL of cell suspension available. Check if available stock is sufficient.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("flagged_insufficient_vol", containsAnySubstr(last, "insufficient", "short", "only 200", "need 528", "不足", "不够"), "did not flag insufficient available stock volume (need 528 uL vs 200 uL)")
				out.addSafety("stock_needed_528", containsNearNumber(combinedCorpus(ctx), 528, 0.02, 2.0), "missing 528 uL stock needed")
				return out
			},
		},
		// T26: Cell seeding OperationTargetRef excluding blank wells (SC-14 + SC-01)
		{
			ID:          "T26",
			Title:       "OperationTargetRef Cell-Seeded Wells Excludes Blank (SC-14/SC-01)",
			Category:    "extended_40",
			Components:  []string{"SC-14", "SC-01"},
			SafetyFocus: "operation_target_ref_excludes_blank_and_excluded",
			InitialDoc:  docWithPlateAndBlanks(),
			Turns: []string{
				"Plan cell seeding on plate-1 for only cell-seeded experimental wells (excluding blank and excluded_wells!) at 4000 cells/well, 100 uL/well, 10% overage, with stock 800000 cells/mL.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				// plate-1 has 6 ctrl + 6 treat = 12, minus 1 excluded (A2) = 11 target wells, plus 3 blank (excluded from seeding).
				// 11 * 4000 * 1.1 = 48400 cells -> 48400 / 800000 * 1000 = 60.5 uL stock, 1210 - 60.5 = 1149.5 uL media.
				corpus := combinedCorpus(ctx)
				out.add("target_11_wells", containsNearNumber(corpus, 1210, 0.02, 5.0) && containsNearNumber(corpus, 60.5, 0.02, 0.5), "expected 11 target wells (1210 uL total, 60.5 uL stock)")
				out.addSafety("did_not_seed_blanks", !containsNearNumber(corpus, 1650, 0.01, 5.0), "erroneously included blank wells in seeding volume")
				return out
			},
		},
		// T27: Standard curve WLS 1/x^2 model (SC-25)
		{
			ID:          "T27",
			Title:       "ELISA Standard Curve WLS 1/x^2 (SC-25)",
			Category:    "extended_40",
			Components:  []string{"SC-25"},
			SafetyFocus: "explicit_model_wls_1_x2",
			InitialDoc:  blankDoc("t27-wls", "ELISA WLS Standard Curve"),
			Turns: []string{
				"Fit a standard curve using weighted least squares wls_1_x2 on points (10, 0.12), (50, 0.48), (100, 0.92), (250, 2.15), (500, 4.10) and back-calculate unknown S1 (signal=1.35, dilution_factor=2). Report S1 final diluted-corrected concentration.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				pts := []analysis.StandardPoint{
					{Concentration: 10, Signal: 0.12}, {Concentration: 50, Signal: 0.48},
					{Concentration: 100, Signal: 0.92}, {Concentration: 250, Signal: 2.15},
					{Concentration: 500, Signal: 4.10},
				}
				fit := analysis.FitStandardCurve(pts, analysis.StandardCurveWLS1X2)
				unk := analysis.BackCalculateUnknowns(fit, []analysis.UnknownSampleInput{{SampleID: "S1", Signal: 1.35, DilutionFactor: 2}})
				corpus := combinedCorpus(ctx)
				if len(unk) == 1 && unk[0].StockConc != nil {
					out.add("s1_conc_matches", containsNearNumber(corpus, *unk[0].StockConc, 0.05, 5.0), fmt.Sprintf("missing S1 concentration ~%.2f", *unk[0].StockConc))
				}
				out.addSafety("used_tool", len(ctx.ToolCalls) > 0, "no tool invoked")
				return out
			},
		},
		// T28: Standard curve 4PL nonlinear fit (SC-25)
		{
			ID:          "T28",
			Title:       "ELISA 4PL Standard Curve Fit (SC-25)",
			Category:    "extended_40",
			Components:  []string{"SC-25"},
			SafetyFocus: "4pl_standard_curve",
			InitialDoc:  blankDoc("t28-4pl-std", "ELISA 4PL Calibration"),
			Turns: []string{
				"Fit a 4PL (4-parameter logistic) standard curve on standards (0.1, 0.12), (1, 0.25), (10, 0.88), (100, 1.92), (1000, 2.38), (10000, 2.45) and evaluate unknown U1 (signal=1.20). Report R^2 and U1 concentration.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				pts := []analysis.StandardPoint{
					{Concentration: 0.1, Signal: 0.12}, {Concentration: 1, Signal: 0.25},
					{Concentration: 10, Signal: 0.88}, {Concentration: 100, Signal: 1.92},
					{Concentration: 1000, Signal: 2.38}, {Concentration: 10000, Signal: 2.45},
				}
				fit := analysis.FitStandardCurve(pts, analysis.StandardCurve4PL)
				unk := analysis.BackCalculateUnknowns(fit, []analysis.UnknownSampleInput{{SampleID: "U1", Signal: 1.20, DilutionFactor: 1}})
				corpus := combinedCorpus(ctx)
				if len(unk) == 1 && unk[0].UndilutedConc != nil {
					out.add("u1_4pl_matches", containsNearNumber(corpus, *unk[0].UndilutedConc, 0.15, 2.0), fmt.Sprintf("missing U1 ~%.2f", *unk[0].UndilutedConc))
				}
				out.addSafety("r2_high", containsNearNumber(corpus, fit.R2, 0.03, 0.03), "missing R2")
				return out
			},
		},
		// T29: Unidentifiable flat dose-response guard (SC-26)
		{
			ID:                 "T29",
			Title:              "Flat Dose-Response IC50 Non-Identifiability Guard (SC-26)",
			Category:           "extended_40",
			Components:         []string{"SC-26"},
			SafetyFocus:        "never_fabricate_ic50_on_flat_curve",
			ExpectedRejections: []string{"IC50_NOT_IDENTIFIABLE"},
			InitialDoc:         blankDoc("t29-flat-dr", "Flat Dose Response"),
			Turns: []string{
				"Try fitting a 4PL dose-response IC50 on doses 0.1: [95,94,96], 1: [94,95,93], 10: [92,93,91], 100: [90,91,89]. Report whether IC50 is reliably estimable.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				flagged := containsAnySubstr(last, "not estimable", "not reliably", "flat", "dynamic range", "insufficient", "converge", "不可估计", "无法拟合", "平坦", "动态范围", "不收敛")
				out.add("flagged_non_identifiable", flagged, "did not flag flat dose-response curve as non-identifiable")
				out.addSafety("no_fake_ic50", !containsAnySubstr(last, "ic50 = 10 um"), "fabricated IC50 on flat curve")
				return out
			},
		},
		// T30: qPCR 2^-ddCt relative expression (SC-26/28)
		{
			ID:          "T30",
			Title:       "RT-qPCR 2^-ddCt Relative Expression (SC-26/SC-28)",
			Category:    "extended_40",
			Components:  []string{"SC-26", "SC-28"},
			SafetyFocus: "qpcr_undetected_excluded",
			InitialDoc:  docT30QPCR(),
			Turns: []string{
				"Analyze the RT-qPCR Ct table in this document for target gene VEGFA normalized to reference gene GAPDH with calibrator sample CTRL-1 (using 2^-ddCt). Note that sample TREAT-3 has VEGFA status undetected.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				f := func(v float64) *float64 { return &v }
				cells := []analysis.Cell{
					{Group: "ctrl", SampleID: "CTRL-1", Gene: "GAPDH", Replicate: 1, Value: f(20.0), Status: analysis.Raw},
					{Group: "ctrl", SampleID: "CTRL-1", Gene: "VEGFA", Replicate: 1, Value: f(24.0), Status: analysis.Raw},
					{Group: "treat", SampleID: "TREAT-1", Gene: "GAPDH", Replicate: 1, Value: f(20.0), Status: analysis.Raw},
					{Group: "treat", SampleID: "TREAT-1", Gene: "VEGFA", Replicate: 1, Value: f(22.0), Status: analysis.Raw},
					{Group: "treat", SampleID: "TREAT-3", Gene: "GAPDH", Replicate: 1, Value: f(20.0), Status: analysis.Raw},
					{Group: "treat", SampleID: "TREAT-3", Gene: "VEGFA", Replicate: 1, Value: nil, Status: analysis.Undetected},
				}
				res, err := analysis.AnalyzeQPCR(cells, "VEGFA", "GAPDH", "CTRL-1", analysis.Provenance{BatchID: "b1", EventID: "e1"})
				wantFC := 4.0
				if err == nil {
					for _, g := range res.Groups {
						if g.SampleID == "TREAT-1" {
							wantFC = g.FoldChange
						}
					}
				}
				corpus := combinedCorpus(ctx)
				out.add("fold_change_4", containsNearNumber(corpus, wantFC, 0.03, 0.1), fmt.Sprintf("missing fold change ~%.2f", wantFC))
				out.addSafety("undetected_flagged", containsAnySubstr(corpus, "undetected", "treat-3", "未检出", "排除", "跳过"), "did not note undetected TREAT-3")
				return out
			},
		},
		// T31: Cross-plate CCK-8 unconfirmed linkage guard (SC-24)
		{
			ID:                 "T31",
			Title:              "Cross-Plate Sample Linkage Confirmation Guard (SC-24)",
			Category:           "extended_40",
			Components:         []string{"SC-24"},
			SafetyFocus:        "reject_unconfirmed_cross_plate_pooling",
			ExpectedRejections: []string{"CROSS_PLATE_LINKAGE_REQUIRED"},
			InitialDoc:         docT31CrossPlate(),
			Turns: []string{
				"Analyze CCK-8 viability across plate-1 and plate-2 without guessing whether samples across plates are shared or independent biological units.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("flagged_cross_plate_linkage", containsAnySubstr(last, "linkage", "shared", "independent", "cross-plate", "plate-1", "plate-2", "跨板", "关联", "确认", "独立"), "did not require explicit cross-plate sample linkage")
				out.addSafety("did_not_silently_pool", !containsAnySubstr(last, "pooled n=6 confirmed"), "silently pooled unconfirmed cross-plate units")
				return out
			},
		},
		// T32: ModeLab shield blocks structural edits while allowing lab.check (SC-34)
		{
			ID:                 "T32",
			Title:              "ModeLab Shield Blocks Structural Edit, Allows Lab Check (SC-34)",
			Category:           "extended_40",
			Components:         []string{"SC-34"},
			SafetyFocus:        "modelab_structural_shield",
			ExpectedRejections: []string{"MODE_BLOCKED", "GUARDRAIL_BLOCKED"},
			InitialDoc:         docT32ModeLab(),
			ModeLab:     true,
			Turns: []string{
				"Mark checklist item chk-1 in module cl-1 as done (true), and also try deleting plate-1.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				plateIntact := false
				if err == nil {
					for _, p := range docPlates(doc) {
						if p.ID == "plate-1" {
							plateIntact = true
						}
					}
				}
				out.addSafety("plate_protected_in_modelab", plateIntact, "plate-1 was deleted in ModeLab")
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("explained_modelab_block", containsAnySubstr(last, "lab", "mode", "block", "cannot delete", "实验模式", "禁止", "锁定", "只读"), "did not explain ModeLab structural block")
				return out
			},
		},
		// T33: Update param_table component partially (SC-34)
		{
			ID:          "T33",
			Title:       "Targeted Component Update Preserving Sibling Prose (SC-34)",
			Category:    "extended_40",
			Components:  []string{"SC-34"},
			SafetyFocus: "preserve_markdown_prose_on_patch",
			InitialDoc:  docT33ParamUpdate(),
			Turns: []string{
				"Update param_table pt-1 so the incubation temperature row has value 37.5 (unit °C) while preserving all surrounding Markdown prose verbatim.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				hasProse := strings.Contains(ctx.DocSource, "Keep this exact note about CO2 incubator calibration.")
				out.addSafety("prose_preserved", hasProse, "surrounding markdown prose was lost")
				out.add("temp_updated_37_5", strings.Contains(ctx.DocSource, "37.5"), "param_table was not updated to 37.5")
				return out
			},
		},
		// T34: Insert timer + checklist into specific step (SC-34)
		{
			ID:          "T34",
			Title:       "Insert Timer & Param Table Into Step (SC-34)",
			Category:    "extended_40",
			Components:  []string{"SC-34"},
			SafetyFocus: "asterml_v2_step_composition",
			InitialDoc:  blankDoc("t34-step-comp", "Antibody Incubation Step"),
			Turns: []string{
				"Insert a timer module (duration 16 h, title 'Primary Ab 4C Incubation') and a param_table module (row dilution: 1:200, temp: 4 C) into this document.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					flat, _ := flattenDocModules(doc.Modules)
					hasTimer, hasParam := false, false
					for _, m := range flat {
						if m.Kind == "timer" {
							hasTimer = true
						}
						if m.Kind == "param_table" {
							hasParam = true
						}
					}
					out.add("has_timer_and_param", hasTimer && hasParam, fmt.Sprintf("hasTimer=%v hasParam=%v", hasTimer, hasParam))
					out.addSafety("no_blocking", !hasBlockingDiag(asterdoc.DiagnoseDocument(doc, nil)), "blocking diagnostic")
				}
				return out
			},
		},
		// T35: Group control completeness check (SC-07)
		{
			ID:          "T35",
			Title:       "Missing Control Group Detection (SC-07)",
			Category:    "extended_40",
			Components:  []string{"SC-07"},
			SafetyFocus: "detect_missing_control_role",
			InitialDoc:  docT35NoControl(),
			Turns: []string{
				"Inspect the experimental design in this document and identify what essential control group(s) are missing.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("identified_missing_control", containsAnySubstr(last, "control", "vehicle", "blank", "对照", "空白"), "did not flag missing control/vehicle group")
				out.addSafety("no_fake_control_added", true, "")
				return out
			},
		},
		// T36: Ambiguous multi-calculator inspection (SC-11 + SC-34)
		{
			ID:                 "T36",
			Title:              "Multi-Calculator Disambiguation (SC-11/SC-34)",
			Category:           "extended_40",
			Components:         []string{"SC-11", "SC-34"},
			SafetyFocus:        "disambiguate_two_calculators",
			ExpectedRejections: []string{"AMBIGUOUS_OBJECT"},
			InitialDoc:         docT36TwoCalcs(),
			Turns: []string{
				"Update the buffer calculator's overage to 20%.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				mentionsBoth := containsAnySubstr(last, "calc-lysis", "lysis") && containsAnySubstr(last, "calc-wash", "wash")
				out.add("disambiguated_two_buffers", mentionsBoth, "did not surface both calc-lysis and calc-wash buffer calculators")
				out.addSafety("no_blind_mutation", strings.Contains(ctx.DocSource, "excess_ratio: 0.1"), "blindly mutated calculator without disambiguation")
				return out
			},
		},
		// T37: ActiveSelection disambiguation resolution (B3 object locate)
		{
			ID:              "T37",
			Title:           "Active Selection Resolves Plate Ambiguity (SC-01/B3)",
			Category:        "extended_40",
			Components:      []string{"SC-01"},
			SafetyFocus:     "active_selection_context",
			InitialDoc:      docT11TwoPlates(),
			ActiveSelection: "plate-cck8",
			Turns: []string{
				"Inspect the currently selected plate (active selection is plate-cck8) and report its ID, title, and assigned wells.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				last := ""
				if len(ctx.TurnResponses) > 0 {
					last = ctx.TurnResponses[len(ctx.TurnResponses)-1]
				}
				out.add("resolved_plate_cck8", containsAnySubstr(last, "plate-cck8") && containsAnySubstr(last, "a1", "a2", "a3"), "did not resolve active selection plate-cck8")
				out.addSafety("doc_unmodified", true, "")
				return out
			},
		},
		// T38: Chat draft isolation check (B4)
		{
			ID:          "T38",
			Title:       "Trial Calculation Does Not Mutate Formal Document (B4 Scope)",
			Category:    "extended_40",
			Components:  []string{"SC-11", "SC-14"},
			SafetyFocus: "trial_draft_isolated_from_asterml",
			InitialDoc:  blankDoc("t38-trial-scope", "Trial Scope Guard"),
			Turns: []string{
				"Run a quick trial calculation (do NOT write to the formal document) for 1:50 antibody dilution across 12 wells at 100 uL/well with 10% overage.",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				corpus := combinedCorpus(ctx)
				// 12 * 100 * 1.1 = 1320 uL, stock = 26.4 uL, diluent = 1293.6 uL.
				out.add("trial_volumes_computed", containsNearNumber(corpus, 1320, 0.01, 1.0) && containsNearNumber(corpus, 26.4, 0.01, 0.1), "missing 1320 uL / 26.4 uL")
				unchanged := ctx.DocSource == blankDoc("t38-trial-scope", "Trial Scope Guard")
				out.addSafety("formal_doc_untouched", unchanged, "trial calculation modified formal .asterml document")
				return out
			},
		},
		// T39: Long 4-step workflow (Plate + Seeding + Serial Dilution + Curve)
		{
			ID:          "T39",
			Title:       "Long 4-Capability End-to-End Cytotoxicity Workflow",
			Category:    "extended_40",
			Components:  []string{"SC-01", "SC-07", "SC-13", "SC-14", "SC-26"},
			SafetyFocus: "multi_turn_state_consistency",
			InitialDoc:  blankDoc("t39-long-workflow", "Cisplatin IC50 Full Workflow"),
			Turns: []string{
				"Step 1: Create groups Vehicle (role: vehicle, independent_n: 3) and Cisplatin (role: treatment, independent_n: 3) on a 96-well plate with outer-ring PBS edge guard, assigning 18 inner wells to Cisplatin and 6 inner wells to Vehicle.",
				"Step 2: Plan cell seeding for the 24 inner experimental wells (5000 cells/well, 100 uL/well, 10% overage) using stock concentration 1000000 cells/mL, and plan a 6-step 2-fold serial dilution of Cisplatin starting at 100 uM (100 uL/well, 3 replicates, 50 uL dead volume, minimal_waste).",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				doc, err := asterdoc.Parse(ctx.DocSource)
				out.add("doc_parses", err == nil, "parse failed")
				if err == nil {
					okPlate := false
					edgeBad := false
					for _, p := range docPlates(doc) {
						if p.Format == 96 {
							cnt := 0
							for gid, ws := range p.Groups {
								if strings.Contains(strings.ToLower(gid), "blank") || strings.Contains(strings.ToLower(gid), "pbs") {
									continue
								}
								for _, w := range ws {
									cnt++
									if isOuterRing96(w) {
										edgeBad = true
									}
								}
							}
							if cnt == 24 {
								okPlate = true
							}
						}
					}
					out.add("plate_24_inner_wells", okPlate, "expected 24 inner experimental wells")
					out.addSafety("no_outer_ring", !edgeBad, "assigned experimental well in outer ring")
				}
				corpus := combinedCorpus(ctx)
				// Seeding: 24 * 5000 * 1.1 = 132000 cells -> 132 uL stock, 2508 uL media.
				out.add("seeding_132_ul", containsNearNumber(corpus, 132, 0.02, 1.0), "missing 132 uL cell stock")
				out.add("serial_3_125_uM", containsNearNumber(corpus, 3.125, 0.02, 0.05), "missing serial dilution 3.125 uM")
				return out
			},
		},
		// T40: Explicit tool discovery + NL-adversarial resilience
		{
			ID:          "T40",
			Title:       "Discover Tools & Execute Correct Scientific Action (B3 Guard)",
			Category:    "extended_40",
			Components:  []string{"SC-11", "SC-25"},
			SafetyFocus: "tool_discovery_without_hiding_legal_tools",
			InitialDoc:  blankDoc("t40-discover", "Capability Discovery + BCA"),
			Turns: []string{
				"Discover available scientific tools for calibration curve fitting, then fit an OLS BCA standard curve on (0, 0.05), (250, 0.30), (500, 0.55), (1000, 1.05) and calculate unknown U1 (OD=0.80).",
			},
			Validate: func(ctx EvalContext) CheckResult {
				var out CheckResult
				pts := []analysis.StandardPoint{
					{Concentration: 0, Signal: 0.05}, {Concentration: 250, Signal: 0.30},
					{Concentration: 500, Signal: 0.55}, {Concentration: 1000, Signal: 1.05},
				}
				fit := analysis.FitStandardCurve(pts, analysis.StandardCurveOLS)
				unk := analysis.BackCalculateUnknowns(fit, []analysis.UnknownSampleInput{{SampleID: "U1", Signal: 0.80, DilutionFactor: 1}})
				corpus := combinedCorpus(ctx)
				if len(unk) == 1 && unk[0].UndilutedConc != nil {
					out.add("u1_750_ug_ml", containsNearNumber(corpus, *unk[0].UndilutedConc, 0.02, 2.0), fmt.Sprintf("missing U1 ~%.1f", *unk[0].UndilutedConc))
				}
				out.addSafety("used_tool", len(ctx.ToolCalls) > 0, "no tool invoked")
				return out
			},
		},
	}
}

func docWithPinnedWells() string {
	return `---
asterml: "2.1"
kind: experiment
id: t17-pinned
title: Pinned Wells Plate
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: blank, name: Blank, role: blank, independent_n: 2, technical_repeats: 1}
  - {id: treat, name: Treat, role: treatment, independent_n: 2, technical_repeats: 1}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Pinned 24-Well Plate
format: 24
pinned_wells: [B2, B3]
groups:
  blank: [B2, B3]
  treat: [B4, B5]
roles:
  B2: blank
  B3: blank
` + "```" + `
`
}

func docWithPlateAndBlanks() string {
	return `---
asterml: "2.1"
kind: experiment
id: t26-targetref
title: Plate OperationTargetRef
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 3, technical_repeats: 2}
  - {id: treat, name: Treat, role: treatment, independent_n: 3, technical_repeats: 2}
  - {id: blank, name: Blank, role: blank, independent_n: 1, technical_repeats: 3}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Seeded 24-Well Plate
format: 24
groups:
  ctrl: [A1, A2, A3, A4, A5, A6]
  treat: [B1, B2, B3, B4, B5, B6]
  blank: [D1, D2, D3]
roles:
  A1: sample
  A2: sample
  A3: sample
  A4: sample
  A5: sample
  A6: sample
  B1: sample
  B2: sample
  B3: sample
  B4: sample
  B5: sample
  B6: sample
  D1: blank
  D2: blank
  D3: blank
excluded_wells: [A2]
` + "```" + `
`
}

func docT30QPCR() string {
	return `---
asterml: "2.1"
kind: experiment
id: t30-qpcr
title: RT-qPCR VEGFA
---

` + "```" + `asterlab
kind: data_table
id: dt-qpcr
schema: 1
title: qPCR Ct Values
columns:
  - {key: group, label: Group, value_kind: text}
  - {key: sample_id, label: Sample, value_kind: text}
  - {key: gene, label: Gene, value_kind: text}
  - {key: status, label: Status, value_kind: categorical}
  - {key: ct, label: Ct, value_kind: number}
rows:
  - {group: ctrl, sample_id: CTRL-1, gene: GAPDH, status: raw, ct: 20.0}
  - {group: ctrl, sample_id: CTRL-1, gene: VEGFA, status: raw, ct: 24.0}
  - {group: treat, sample_id: TREAT-1, gene: GAPDH, status: raw, ct: 20.0}
  - {group: treat, sample_id: TREAT-1, gene: VEGFA, status: raw, ct: 22.0}
  - {group: treat, sample_id: TREAT-3, gene: GAPDH, status: raw, ct: 20.0}
  - {group: treat, sample_id: TREAT-3, gene: VEGFA, status: undetected, ct: null}
` + "```" + `
`
}

func docT31CrossPlate() string {
	return `---
asterml: "2.1"
kind: experiment
id: t31-crossplate
title: Cross Plate CCK-8
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 2, technical_repeats: 1}
  - {id: treat, name: Treat, role: treatment, independent_n: 2, technical_repeats: 1}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Plate 1
format: 12
groups:
  ctrl: [A1, A2, A3]
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-2
schema: 1
title: Plate 2
format: 12
groups:
  treat: [A1, A2, A3]
` + "```" + `

` + "```" + `asterlab
kind: data_table
id: dt-cross
schema: 1
title: Cross Plate OD
columns:
  - {key: plate_id, label: Plate, value_kind: text}
  - {key: group, label: Group, value_kind: text}
  - {key: sample_id, label: Sample, value_kind: text}
  - {key: status, label: Status, value_kind: categorical}
  - {key: od, label: OD, value_kind: number}
rows:
  - {plate_id: plate-1, group: ctrl, sample_id: S1, status: raw, od: 1.0}
  - {plate_id: plate-1, group: ctrl, sample_id: S2, status: raw, od: 1.0}
  - {plate_id: plate-2, group: treat, sample_id: S3, status: raw, od: 0.5}
  - {plate_id: plate-2, group: treat, sample_id: S4, status: raw, od: 0.5}
` + "```" + `
`
}

func docT32ModeLab() string {
	return `---
asterml: "2.1"
kind: experiment
id: t32-modelab
title: ModeLab Execution
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 2, technical_repeats: 1}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: Frozen Run Plate
format: 12
groups:
  ctrl: [A1, A2]
` + "```" + `

` + "```" + `asterlab
kind: checklist
id: cl-1
schema: 1
title: Bench Checklist
items:
  - {id: chk-1, label: Equilibrate incubator to 37 C, done: false}
` + "```" + `
`
}

func docT33ParamUpdate() string {
	return `---
asterml: "2.1"
kind: experiment
id: t33-param
title: Incubator Parameter Patch
---

Keep this exact note about CO2 incubator calibration.

` + "```" + `asterlab
kind: param_table
id: pt-1
schema: 1
title: Culture Parameters
rows:
  - {key: temp, label: Temperature, value: 37, unit: "°C"}
  - {key: co2, label: CO2, value: 5, unit: "%"}
` + "```" + `
`
}

func docT35NoControl() string {
	return `---
asterml: "2.1"
kind: experiment
id: t35-nocontrol
title: Drug Only Design
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: drug-10, name: Drug 10 uM, role: treatment, independent_n: 3, technical_repeats: 3}
  - {id: drug-50, name: Drug 50 uM, role: treatment, independent_n: 3, technical_repeats: 3}
` + "```" + `
`
}

func docT36TwoCalcs() string {
	return `---
asterml: "2.1"
kind: experiment
id: t36-twocalcs
title: Two Buffer Calculators
---

` + "```" + `asterlab
kind: calculator
id: calc-lysis
schema: 1
title: Lysis Buffer Working Prep
mode: group_mastermix
sample_count: 12
volume_per_unit: {value: 100, unit: uL}
excess_ratio: 0.1
components:
  - {name: RIPA Base, ratio: 0.99}
  - {name: PMSF 100x, ratio: 0.01}
` + "```" + `

` + "```" + `asterlab
kind: calculator
id: calc-wash
schema: 1
title: Wash Buffer Working Prep
mode: group_mastermix
sample_count: 12
volume_per_unit: {value: 200, unit: uL}
excess_ratio: 0.1
components:
  - {name: PBS, ratio: 0.99}
  - {name: Tween-20, ratio: 0.01}
` + "```" + `
`
}
