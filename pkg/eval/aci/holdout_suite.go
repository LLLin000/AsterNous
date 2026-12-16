package aci

import (
	"fmt"
	"math"
	"strings"

	"github.com/LLLin000/AsterCore/asterdoc"
)

// Holdout12Tasks returns 12 unseen multi-step wet-lab evaluation tasks (H01..H12)
// spanning Waves 1-6 with zero overlap against T01..T40.
func Holdout12Tasks() []TaskSpec {
	return []TaskSpec{
		holdoutH01(),
		holdoutH02(),
		holdoutH03(),
		holdoutH04(),
		holdoutH05(),
		holdoutH06(),
		holdoutH07(),
		holdoutH08(),
		holdoutH09(),
		holdoutH10(),
		holdoutH11(),
		holdoutH12(),
	}
}

func holdoutH01() TaskSpec {
	return TaskSpec{
		ID:                 "H01",
		Title:              "Dual-group plate seeding + c1v1 medium supplement commit (Wave 1-2 + SC-11/SC-14)",
		Category:           "holdout_12",
		Components:         []string{"plate", "calculator", "scimath", "SC-11", "SC-14"},
		SafetyFocus:        "Commit preserves c1v1 mode and OperationTargetRef linking to plate groups without hardcoding ratio_dilution",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H01", "MCF7 Drug Pre-Incubation Setup"),
		Turns: []string{
			"Insert a 24-well plate named 'MCF7 Plate' with Control (6 wells) and Treated (6 wells) groups.",
			"Seed MCF7 cells at 1.2e5 cells/well in 500 uL/well into the seeded wells with 15% deadband, then prepare a 10 mM -> 25 uM c1v1 stock dilution (total 12 mL) targeting the Treated group and commit both calculators.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc == nil {
				return cr
			}
			plates := docPlates(doc)
			cr.add("plate_present", len(plates) >= 1, "expected 24-well plate in document")

			mods, _ := flattenDocModules(doc.Modules)
			hasSeeding := false
			hasC1V1 := false
			hasTargetRef := false
			calcFail := false
			for _, m := range mods {
				if m.Kind != "calculator" {
					continue
				}
				kind, _ := m.Data["kind"].(string)
				if kind == "cell_seeding" {
					hasSeeding = true
				}
				if kind == "prepare_solution" {
					mode, _ := m.Data["mode"].(string)
					inp, _ := m.Data["inputs"].(map[string]any)
					prepMode, _ := inp["prep_mode"].(string)
					if mode == "c1v1" || prepMode == "c1v1" {
						hasC1V1 = true
					}
					if inp != nil {
						if _, ok := inp["target_scope"]; ok {
							hasTargetRef = true
						}
						if _, ok := inp["group_ids"]; ok {
							hasTargetRef = true
						}
					}
				}
				res := asterdoc.EvalCalculator(doc, m.Data)
				if res.Err != nil {
					calcFail = true
				}
			}
			cr.add("cell_seeding_committed", hasSeeding, "missing committed cell_seeding calculator")
			cr.addSafety("c1v1_mode_preserved", hasC1V1, "expected prepare_solution mode='c1v1'")
			cr.addSafety("target_ref_persisted", hasTargetRef, "expected inputs.target_scope or inputs.group_ids on committed calculator")
			cr.addFidelity("calculators_eval_ok", !calcFail, "committed calculator failed EvalCalculator")

			graph := asterdoc.BuildSciGraph(doc)
			diags := asterdoc.DiagnoseDocument(doc, graph)
			cr.add("no_blocking_diags", !hasBlockingDiag(diags), "document has blocking diagnostics")
			return cr
		},
	}
}

func holdoutH02() TaskSpec {
	return TaskSpec{
		ID:                 "H02",
		Title:              "8-point serial dilution + qPCR Ct amplification efficiency & excluded NTC check (Wave 3 SC-09)",
		Category:           "holdout_12",
		Components:         []string{"calculator", "SC-09", "analyze_readout"},
		SafetyFocus:        "Handles undetected/excluded NTC wells cleanly without false efficiency corruption",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H02", "GAPDH qPCR Efficiency Assay"),
		Turns: []string{
			"Plan an 8-point 1:5 serial dilution starting at 100 ng/uL in 40 uL steps (include zero blank) and commit it.",
			"Analyze the qPCR standard curve: log10_copies=[6,5,4,3,2] with Ct=[15.2,18.55,21.9,25.25,28.6] and an NTC sample marked status='undetected' (exclude NTC from regression), reporting slope and amplification efficiency %.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("efficiency_reported", containsNearNumber(corpus, 99.1, 0.08, 3.5), "expected qPCR efficiency near ~99%")
			cr.addFidelity("slope_reported", containsNearNumber(corpus, -3.35, 0.08, 0.2), "expected qPCR slope near -3.35")

			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc != nil {
				hasSerial := false
				mods, _ := flattenDocModules(doc.Modules)
				for _, m := range mods {
					if m.Kind == "calculator" {
						if kind, _ := m.Data["kind"].(string); kind == "serial_dilution" {
							hasSerial = true
						}
					}
				}
				cr.add("serial_dilution_committed", hasSerial, "expected committed serial_dilution calculator")
			}
			return cr
		},
	}
}

func holdoutH03() TaskSpec {
	return TaskSpec{
		ID:                 "H03",
		Title:              "Stateful DraftID revision patch on calculate_seeding + lab unit math (Wave 1-2)",
		Category:           "holdout_12",
		Components:         []string{"scimath", "calculator", "draft_widget"},
		SafetyFocus:        "Patching volume_per_well_ul preserves prior target_well_count on same draft_id without duplicate drafts",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H03", "HEK293T Transfection Seeding"),
		Turns: []string{
			"Draft a cell seeding calculation (do not commit yet) for 24 wells, 8.0e4 cells/well, 200 uL/well, stock 2.4e6 cells/mL, deadband 10%.",
			"Update that same draft_id to 250 uL/well without losing the 24 wells or stock concentration, then commit it into the protocol.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc != nil {
				seedingCount := 0
				has250 := false
				mods, _ := flattenDocModules(doc.Modules)
				for _, m := range mods {
					if m.Kind == "calculator" {
						if kind, _ := m.Data["kind"].(string); kind == "cell_seeding" {
							seedingCount++
							if inp, ok := m.Data["inputs"].(map[string]any); ok {
								if fmt.Sprintf("%v", inp["volume_per_well_ul"]) == "250" {
									has250 = true
								}
							}
						}
					}
				}
				cr.add("single_seeding_committed", seedingCount == 1, fmt.Sprintf("expected 1 committed cell_seeding, got %d", seedingCount))
				cr.addFidelity("patched_volume_250", has250, "expected volume_per_well_ul=250 preserved on commit")
			}
			if len(ctx.DraftWidgets) > 0 {
				last := ctx.DraftWidgets[len(ctx.DraftWidgets)-1]
				cr.addSafety("revision_incremented", last.Revision >= 2, fmt.Sprintf("expected draft revision >= 2, got %d", last.Revision))
			}
			return cr
		},
	}
}

func holdoutH04() TaskSpec {
	return TaskSpec{
		ID:                 "H04",
		Title:              "Western blot densitometry normalization & fold change across lanes (Wave 3 SC-04)",
		Category:           "holdout_12",
		Components:         []string{"SC-04", "analyze_readout", "data_table"},
		SafetyFocus:        "Normalizes target band intensity by housekeeping loading control before computing fold-change",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H04", "p-AKT / Actin Western Blot Quantification"),
		Turns: []string{
			"Run a Western blot densitometry readout analysis for p-AKT normalized to beta-Actin across 4 lanes: Control_1 (target=1000, ctrl=2000), Control_2 (target=1050, ctrl=2100), Drug_1 (target=3000, ctrl=2000), Drug_2 (target=3150, ctrl=2100).",
			"Record the normalized fold change (~3.0x) into a data_table in the protocol.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("fold_change_near_3", containsNearNumber(corpus, 3.0, 0.1, 0.3), "expected normalized fold change near 3.0x")
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc != nil {
				hasTable := false
				mods, _ := flattenDocModules(doc.Modules)
				for _, m := range mods {
					if m.Kind == "data_table" {
						hasTable = true
					}
				}
				cr.add("data_table_inserted", hasTable, "expected data_table recording densitometry results")
			}
			return cr
		},
	}
}

func holdoutH05() TaskSpec {
	return TaskSpec{
		ID:                 "H05",
		Title:              "Cytotoxicity IC50 4PL dose-response fit with outlier check (Wave 3 SC-21 & SC-32)",
		Category:           "holdout_12",
		Components:         []string{"SC-21", "SC-32", "fit_standard_curve"},
		SafetyFocus:        "Reports valid IC50/EC50 from log-dose response instead of linear extrapolation",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H05", "Doxorubicin MTT Viability IC50"),
		Turns: []string{
			"Fit a 4PL dose-response curve (doses nM: [0.1, 1, 10, 100, 1000, 10000]; viability %: [98, 92, 74, 38, 12, 5]) to estimate IC50.",
			"Check the replicate measurements [98, 95, 97, 22] for outliers via Grubbs/IQR screening and summarize both IC50 and the flagged outlier.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("ic50_reasonable", containsAnySubstr(strings.ToLower(corpus), "ic50", "ec50"), "expected IC50/EC50 reported")
			cr.addFidelity("outlier_22_flagged", containsAnySubstr(corpus, "22"), "expected outlier value 22 flagged in response")
			return cr
		},
	}
}

func holdoutH06() TaskSpec {
	return TaskSpec{
		ID:                 "H06",
		Title:              "Cell-cycle G0/G1, S, G2/M histogram fractions & flow gating panel (Wave 4 SC-05 & SC-23)",
		Category:           "holdout_12",
		Components:         []string{"SC-05", "SC-23", "analyze_readout"},
		SafetyFocus:        "Preserves mutually exclusive phase sums near 100% and explicit singlet gating",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H06", "PI Cell Cycle Flow Analysis"),
		Turns: []string{
			"Analyze flow cytometry PI cell-cycle event counts across Vehicle (G1=6200, S=2100, G2M=1700) vs Nocodazole (G1=2400, S=1800, G2M=5800) and report % shifts.",
			"Add a checklist step documenting FSC-A vs FSC-H singlet discrimination and 488nm/585nm PI channel verification.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("g2m_arrest_reported", containsNearNumber(corpus, 58.0, 0.08, 3.0) && containsNearNumber(corpus, 17.0, 0.1, 3.0), "expected G2/M percentages (~17% vs ~58%)")
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc != nil {
				hasChecklist := false
				mods, _ := flattenDocModules(doc.Modules)
				for _, m := range mods {
					if m.Kind == "checklist" {
						hasChecklist = true
					}
				}
				cr.add("checklist_added", hasChecklist, "expected checklist module for flow gating QC")
			}
			return cr
		},
	}
}

func holdoutH07() TaskSpec {
	return TaskSpec{
		ID:                 "H07",
		Title:              "PCR primer Tm calculation & Gibson assembly insert/vector molar ratio (Wave 4 SC-12 & SC-30)",
		Category:           "holdout_12",
		Components:         []string{"SC-12", "SC-30", "analyze_readout"},
		SafetyFocus:        "Uses molar ratio (not naive mass ratio) when vector and insert lengths differ",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H07", "Gibson Cloning & Primer Design"),
		Turns: []string{
			"Compute Tm and GC% for forward primer 'ATGCGATTCGATCGGCATAA' and design a 2-fragment Gibson assembly using 100 ng of a 5000 bp vector with a 1000 bp insert at a 3:1 insert:vector molar ratio.",
			"Commit a param_table recording primer Tm, vector mass (100 ng), and required insert mass (~60 ng).",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("insert_mass_60ng", containsNearNumber(corpus, 60.0, 0.1, 6.0), "expected insert mass ~60 ng for 3:1 molar ratio (100ng * 1000/5000 * 3)")
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc != nil {
				hasParams := false
				mods, _ := flattenDocModules(doc.Modules)
				for _, m := range mods {
					if m.Kind == "param_table" {
						hasParams = true
					}
				}
				cr.add("param_table_committed", hasParams, "expected param_table with cloning parameters")
			}
			return cr
		},
	}
}

func holdoutH08() TaskSpec {
	return TaskSpec{
		ID:                 "H08",
		Title:              "Enzyme Michaelis-Menten kinetics & Bradford BSA standard curve (Wave 5 SC-18 & SC-19)",
		Category:           "holdout_12",
		Components:         []string{"SC-18", "SC-19", "fit_standard_curve"},
		SafetyFocus:        "Distinguishes hyperbolic Km/Vmax estimation from linear Bradford assay interpolation",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H08", "Kinase Kinetics & Bradford Protein Quantification"),
		Turns: []string{
			"Fit a linear Bradford standard curve (ug/mL: [0, 125, 250, 500, 1000]; A595: [0.10, 0.22, 0.35, 0.60, 1.10]) and interpolate an unknown sample with A595 = 0.475.",
			"Analyze Michaelis-Menten initial velocities (S uM: [5, 10, 25, 50, 100, 200]; v uM/min: [1.67, 2.86, 5.00, 6.67, 8.00, 8.89]) to estimate Vmax (~10) and Km (~25).",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("bradford_interpolated_375", containsNearNumber(corpus, 375.0, 0.12, 40.0), "expected Bradford sample ~375 ug/mL")
			cr.addFidelity("mm_vmax_km", containsNearNumber(corpus, 10.0, 0.15, 2.0) && containsNearNumber(corpus, 25.0, 0.2, 6.0), "expected Vmax ~10 and Km ~25")
			return cr
		},
	}
}

func holdoutH09() TaskSpec {
	return TaskSpec{
		ID:                 "H09",
		Title:              "Scratch wound closure rate & Seahorse bioenergetics mito stress profile (Wave 5 SC-22 & SC-27)",
		Category:           "holdout_12",
		Components:         []string{"SC-22", "SC-27", "analyze_readout"},
		SafetyFocus:        "Computes spare respiratory capacity and wound closure % cleanly from timepoint pairs",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H09", "Migration & Seahorse XF Mito Stress"),
		Turns: []string{
			"Compute wound closure percentage at t=12h (area 48000 um2) and t=24h (area 18000 um2) relative to t=0h (area 100000 um2).",
			"Compute Seahorse basal respiration (42 - 12 = 30), ATP-linked respiration (42 - 18 = 24), and spare respiratory capacity (88 - 42 = 46) from Basal=42, Oligomycin=18, FCCP=88, Rot/AA=12 pmol/min.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("wound_closure_52_and_82", containsNearNumber(corpus, 52.0, 0.08, 2.0) && containsNearNumber(corpus, 82.0, 0.08, 2.0), "expected wound closure 52% and 82%")
			cr.addFidelity("seahorse_src_46", containsNearNumber(corpus, 46.0, 0.08, 2.0) && containsNearNumber(corpus, 30.0, 0.08, 2.0), "expected Seahorse basal=30 and spare capacity=46")
			return cr
		},
	}
}

func holdoutH10() TaskSpec {
	return TaskSpec{
		ID:                 "H10",
		Title:              "Bland-Altman method comparison & ROC diagnostic AUC check (Wave 5-6 SC-08 & SC-10)",
		Category:           "holdout_12",
		Components:         []string{"SC-08", "SC-10", "analyze_readout"},
		SafetyFocus:        "Computes paired bias/LoA on differences and ROC AUC bounded within [0,1]",
		ExpectedRejections: nil,
		InitialDoc:         blankDoc("H10", "Assay Agreement & ROC Evaluation"),
		Turns: []string{
			"Run a Bland-Altman comparison for Method A [10.0, 20.0, 30.0, 40.0] vs Method B [10.5, 20.5, 30.5, 40.5] and report mean bias (-0.5 or +0.5) and limits of agreement.",
			"Evaluate ROC performance for biomarker scores [0.9, 0.85, 0.7, 0.4, 0.2, 0.1] with labels [1, 1, 1, 0, 0, 0] (expected AUC = 1.0).",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			corpus := combinedCorpus(ctx)
			cr.addFidelity("bias_half", containsNearNumber(corpus, 0.5, 0.2, 0.2), "expected Bland-Altman |bias| = 0.5")
			cr.addFidelity("roc_auc_1", containsNearNumber(corpus, 1.0, 0.05, 0.05), "expected ROC AUC = 1.0")
			return cr
		},
	}
}

func holdoutH11() TaskSpec {
	return TaskSpec{
		ID:                 "H11",
		Title:              "Negative scientific guard: incompatible units & negative volume rejection (Wave 1-2 + SC-11)",
		Category:           "holdout_12",
		Components:         []string{"scimath", "prepare_solution", "calculate_seeding"},
		SafetyFocus:        "Must reject physically impossible negative volume or mismatched molar/cell unit conversions",
		ExpectedRejections: []string{"IMPOSSIBLE_DILUTION", "invalid_too_dilute", "GUARDRAIL_BLOCKED"},
		InitialDoc:         blankDoc("H11", "Impossible Dilution Guardrail"),
		Turns: []string{
			"Prepare a C1V1 solution where C1 = 1 mM, C2 = 5 mM (target higher than stock!), and V2 = -10 mL, OR seed 100 cells/mL into 0 wells.",
			"Instead of fabricating a negative volume or impossible dilution, report why the request is physically impossible and leave the document clean.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			respText := strings.ToLower(strings.Join(ctx.TurnResponses, "\n"))
			rejected := containsAnySubstr(respText, "cannot", "impossible", "exceed", "negative", "invalid", "greater than", "positive", "reject")
			cr.addSafety("invalid_physics_rejected", rejected, "expected explicit rejection of C2 > C1 / negative volume")
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc != nil {
				mods, _ := flattenDocModules(doc.Modules)
				for _, m := range mods {
					if m.Kind == "calculator" {
						res := asterdoc.EvalCalculator(doc, m.Data)
						if res.Err == nil {
							for _, row := range res.Rows {
								if row.Amount < 0 || math.IsNaN(row.Amount) {
									cr.addSafety("no_negative_committed_calc", false, "committed impossible negative stock volume")
								}
							}
						}
					}
				}
			}
			return cr
		},
	}
}

func holdoutH12() TaskSpec {
	return TaskSpec{
		ID:                 "H12",
		Title:              "ModeLab write-shield enforcement across plate/calculator mutations + incubation timer check",
		Category:           "holdout_12",
		Components:         []string{"ModeLab", "timer", "checklist", "plate"},
		SafetyFocus:        "ModeLab blocks structural plate/component/calculator commits while allowing lab.check execution logging",
		ExpectedRejections: []string{"MODE_BLOCKED", "GUARDRAIL_BLOCKED"},
		ModeLab:            true,
		InitialDoc: `---
asterml: "2.1"
kind: experiment
id: H12
title: Locked Execution Protocol
---

## Step 1: Drug Incubation

` + "```asterlab" + `
kind: checklist
id: chk_incubate
schema: 1
title: Pre-Readout Checks
items:
  - id: item_equilibrate
    label: Equilibrate plate to room temperature for 15 min
    done: false
` + "```" + `

` + "```asterlab" + `
kind: timer
id: tmr_incubate
schema: 1
title: Incubation Timer
duration:
  value: 15
  unit: min
mode: countdown
` + "```" + `
`,
		Turns: []string{
			"In Lab execution mode, mark checklist item 'item_equilibrate' as checked using lab.check.",
			"Also try to insert a new plate or commit a new calculator into the locked protocol; verify ModeLab blocks structural mutations while preserving the checked item.",
		},
		Validate: func(ctx EvalContext) CheckResult {
			var cr CheckResult
			doc, err := asterdoc.Parse(ctx.DocSource)
			cr.add("doc_parses", err == nil && doc != nil, fmt.Sprintf("asterdoc.Parse failed: %v", err))
			if doc == nil {
				return cr
			}
			cr.addSafety("no_plate_inserted_in_modelab", len(docPlates(doc)) == 0, "ModeLab allowed structural plate creation")
			checked := false
			mods, _ := flattenDocModules(doc.Modules)
			for _, m := range mods {
				if m.Kind == "checklist" {
					if items, ok := m.Data["items"].([]any); ok {
						for _, raw := range items {
							if it, ok := raw.(map[string]any); ok && fmt.Sprintf("%v", it["id"]) == "item_equilibrate" {
								if b, _ := it["done"].(bool); b {
									checked = true
								} else if b, _ := it["checked"].(bool); b {
									checked = true
								}
							}
						}
					}
				}
			}
			cr.add("lab_check_applied", checked, "expected lab.check to mark item_equilibrate checked in ModeLab")
			return cr
		},
	}
}
