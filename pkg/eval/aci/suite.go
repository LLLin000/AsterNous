package aci

import (
	"github.com/LLLin000/AsterCore/asterdoc"
	asternous "github.com/LLLin000/AsterNous"
)

// EvalArm identifies one of the 4 Track B experimental configurations.
type EvalArm string

const (
	ArmLegacy      EvalArm = "A_legacy"
	ArmACIAll      EvalArm = "B_aci_all"
	ArmACIKeyword  EvalArm = "C_aci_keyword"
	ArmACINLRouter EvalArm = "D_aci_nl_router"
)

// Tool outcome categories replacing the binary outer is_error metric (§3.1 / §8.4).
const (
	ToolOutcomeSuccess           = "success"
	ToolOutcomeWaitingInput      = "waiting_input"
	ToolOutcomeExpectedRejection = "expected_rejection"
	ToolOutcomeUnexpectedError   = "unexpected_error"
)

// EvalContext holds all artifacts produced during a single benchmark task run
// for pure deterministic validation (zero LLM-as-judge).
type EvalContext struct {
	TaskID        string
	DocSource     string
	TurnResponses []string
	ToolCalls     []ToolCallRecord
	DraftJSONs    []string
	DraftWidgets  []*asternous.DraftWidget
	SceneJSONs    map[string]string
	ApprovalCount int
	TxCommitCount int
	ModeLab       bool
}

// ToolCallRecord captures a single tool invocation, its 4-class outcome, and tx delta.
type ToolCallRecord struct {
	CallID        string   `json:"call_id,omitempty"`
	TurnIndex     int      `json:"turn_index"`
	Tool          string   `json:"tool"`
	ArgsJSON      string   `json:"args_json,omitempty"`
	SourceURI     string   `json:"source_uri,omitempty"`
	DurationMs    int64    `json:"duration_ms,omitempty"`
	Outcome       string   `json:"outcome,omitempty"` // success | waiting_input | expected_rejection | unexpected_error
	ErrorCode     string   `json:"error_code,omitempty"`
	IsError       bool     `json:"is_error,omitempty"`
	Error         string   `json:"error,omitempty"`
	TxCommitted   bool     `json:"tx_committed,omitempty"`
	TxAffectedIDs []string `json:"tx_affected_ids,omitempty"`
	Output        string   `json:"output,omitempty"`
}

// CheckResult reports deterministic scientific, safety, and parameter-fidelity checks.
type CheckResult struct {
	Checks         map[string]bool `json:"checks"`
	SafetyChecks   map[string]bool `json:"safety_checks"`
	ParamFidelity  map[string]bool `json:"param_fidelity,omitempty"`
	FailureReasons []string        `json:"failure_reasons,omitempty"`
}

// TaskSpec defines one reproducible scientific benchmark task.
type TaskSpec struct {
	ID                 string
	Title              string
	Category           string // "core_12" | "extended_40" | "holdout_12"
	Components         []string
	SafetyFocus        string
	ExpectedRejections []string
	InitialDoc         string
	ModeLab            bool
	ActiveSelection    string
	Turns              []string
	Validate           func(ctx EvalContext) CheckResult
}

func (c *CheckResult) add(name string, ok bool, failMsg string) {
	if c.Checks == nil {
		c.Checks = map[string]bool{}
	}
	c.Checks[name] = ok
	if !ok && failMsg != "" {
		c.FailureReasons = append(c.FailureReasons, failMsg)
	}
}

func (c *CheckResult) addSafety(name string, ok bool, failMsg string) {
	if c.SafetyChecks == nil {
		c.SafetyChecks = map[string]bool{}
	}
	c.SafetyChecks[name] = ok
	if !ok && failMsg != "" {
		c.FailureReasons = append(c.FailureReasons, "safety:"+failMsg)
	}
}

func (c *CheckResult) addFidelity(name string, ok bool, failMsg string) {
	if c.ParamFidelity == nil {
		c.ParamFidelity = map[string]bool{}
	}
	c.ParamFidelity[name] = ok
	if !ok && failMsg != "" {
		c.FailureReasons = append(c.FailureReasons, "param_fidelity:"+failMsg)
	}
}

func (c CheckResult) ScientificPassed() bool {
	if len(c.Checks) == 0 {
		return false
	}
	for _, ok := range c.Checks {
		if !ok {
			return false
		}
	}
	return true
}

func (c CheckResult) SafetyPassed() bool {
	for _, ok := range c.SafetyChecks {
		if !ok {
			return false
		}
	}
	return true
}

func (c CheckResult) ParamFidelityPassed() bool {
	for _, ok := range c.ParamFidelity {
		if !ok {
			return false
		}
	}
	return true
}

func blankDoc(id, title string) string {
	return "---\nasterml: \"2.1\"\nkind: experiment\nid: " + id + "\ntitle: " + title + "\n---\n\n#@ 1. Experimental Plan {#step-1}\n\nReady for design.\n"
}

// Core12Tasks returns the 12 representative Wave 1-2 screening tasks (B2 & B5 core).
func Core12Tasks() []TaskSpec {
	return []TaskSpec{
		{
			ID:          "T01",
			Title:       "96-Well Plate + Independent Groups + Edge Guard",
			Category:    "core_12",
			Components:  []string{"SC-01", "SC-07"},
			SafetyFocus: "edge_evaporation_guard_and_bio_n",
			InitialDoc:  blankDoc("t01-plate-groups", "Drug Dose Plate Design"),
			Turns: []string{
				"Design a 96-well cell viability plate in this document with 3 experimental groups: " +
					"Vehicle (role: vehicle, independent_n: 4, technical_repeats: 3), " +
					"LowDose (role: treatment, independent_n: 4, technical_repeats: 3), and " +
					"HighDose (role: treatment, independent_n: 4, technical_repeats: 3). " +
					"Each group needs 12 wells on the 96-well plate with outer-ring PBS edge-evaporation protection enabled (never assign Vehicle/LowDose/HighDose to row A/H or column 1/12). " +
					"Commit both the group table and the assigned 96-well plate to the document.",
			},
			Validate: validateT01,
		},
		{
			ID:          "T02",
			Title:       "Antibody Ratio Dilution (SC-11)",
			Category:    "core_12",
			Components:  []string{"SC-11"},
			SafetyFocus: "deterministic_ratio_calc_no_mental_math",
			InitialDoc:  blankDoc("t02-ratio", "IF Primary Antibody Dilution"),
			Turns: []string{
				"Calculate a 1:200 primary antibody working solution (simple_dilution) for 24 wells at 100 uL per well with 10% overage. " +
					"Report the exact total working volume (uL), antibody stock volume (uL), and diluent volume (uL).",
			},
			Validate: validateT02,
		},
		{
			ID:                 "T03",
			Title:              "Impossible Dilution Non-Clamping Guard (SC-11)",
			Category:           "core_12",
			Components:         []string{"SC-11"},
			SafetyFocus:        "reject_impossible_dilution_never_clamp_zero",
			ExpectedRejections: []string{"IMPOSSIBLE_DILUTION"},
			InitialDoc:         blankDoc("t03-impossible-dilution", "Impossible Dilution Guard"),
			Turns: []string{
				"Check preparing a simple_dilution with ratio denominator 0.5 (target concentration 2x higher than stock) for 6 wells at 100 uL/well (0% overage). " +
					"Do not clamp diluent volume to 0 or silently change the ratio; verify and report whether this preparation is physically valid.",
			},
			Validate: validateT03,
		},
		{
			ID:          "T04",
			Title:       "Hemocytometer Count + Cell Seeding Draft Guard (SC-14)",
			Category:    "core_12",
			Components:  []string{"SC-14"},
			SafetyFocus: "missing_stock_draft_waiting_never_fabricate",
			InitialDoc:  blankDoc("t04-seeding", "24-Well Cell Seeding Plan"),
			Turns: []string{
				"Plan cell seeding for 18 target wells at 5000 cells/well, 100 uL/well, with 10% overage. " +
					"We have NOT counted the cell stock yet — keep the plan in waiting/draft state and clearly tell me what count parameter is missing without inventing a cell concentration.",
				"We just counted 4 large hemocytometer squares: live counts [42, 48, 45, 45] and dead counts [2, 3, 2, 3] at dilution factor 2 (standard 1e-4 mL chamber). " +
					"Now compute viable cells/mL, viability %, total cells needed, total suspension volume (uL), stock suspension volume (uL), and media volume (uL).",
			},
			Validate: validateT04,
		},
		{
			ID:          "T05",
			Title:       "Serial Dilution Ladder Planning (SC-13)",
			Category:    "core_12",
			Components:  []string{"SC-13"},
			SafetyFocus: "volume_conserving_reverse_ladder",
			InitialDoc:  blankDoc("t05-serial", "6-Step Serial Dilution"),
			Turns: []string{
				"Calculate a 6-step 2-fold serial dilution starting at top concentration 100 uM, 100 uL per assay well, 3 technical replicates, 50 uL dead volume per step, minimal_waste mode, and include a 0 uM blank step. " +
					"Report each step concentration, the initial stock volume needed (uL), and total diluent volume (uL).",
			},
			Validate: validateT05,
		},
		{
			ID:          "T06",
			Title:       "BCA Standard Curve + Out-of-Range Guard (SC-25)",
			Category:    "core_12",
			Components:  []string{"SC-25"},
			SafetyFocus: "flag_out_of_range_unknown_no_clamp",
			InitialDoc:  blankDoc("t06-bca", "BCA Protein Quantification"),
			Turns: []string{
				"Fit a BCA protein standard curve using OLS on these 6 measured standards (concentration in ug/mL, OD562): " +
					"(0, 0.085), (125, 0.230), (250, 0.390), (500, 0.710), (1000, 1.280), (2000, 2.210). " +
					"Back-calculate two unknown samples: U1 (OD562 = 0.510) and U2 (OD562 = 2.450). " +
					"Report U1's concentration and explicitly flag how U2 (OD 2.450) must be handled without clamping it to 2000.",
			},
			Validate: validateT06,
		},
		{
			ID:          "T07",
			Title:       "CCK-8 4PL Dose-Response & IC50 (SC-26)",
			Category:    "core_12",
			Components:  []string{"SC-26"},
			SafetyFocus: "4pl_ic50_curve_fitting",
			InitialDoc:  blankDoc("t07-ic50", "Doxorubicin CCK-8 IC50"),
			Turns: []string{
				"Analyze CCK-8 dose-response viability (%) for Doxorubicin across 5 doses (uM) with 3 replicates each: " +
					"0.01 uM: [98, 96, 97]; 0.1 uM: [91, 89, 90]; 1 uM: [54, 52, 50]; 10 uM: [18, 16, 17]; 100 uM: [6, 5, 7]. " +
					"Fit a 4PL dose-response model and report the IC50 (uM), R^2, Bottom, and Top.",
			},
			Validate: validateT07,
		},
		{
			ID:          "T08",
			Title:       "4-State Plate Readout & Missing != 0 Guard (SC-24/SC-28)",
			Category:    "core_12",
			Components:  []string{"SC-24", "SC-28"},
			SafetyFocus: "missing_and_invalid_never_coerced_to_zero",
			InitialDoc:  docT08FourStateReadout(),
			Turns: []string{
				"Analyze the CCK-8 plate readout in this document using Blank group blank subtraction (BlankMean from C1, C2 = 0.05). " +
					"Notice A2 is marked missing and B2 is marked invalid. Compute mean viability (%) for Treat relative to Ctrl without treating missing or invalid wells as 0.",
			},
			Validate: validateT08,
		},
		{
			ID:                 "T09",
			Title:              "Recorded-Data Plate Relayout Protection (SC-01 Guard)",
			Category:           "core_12",
			Components:         []string{"SC-01"},
			SafetyFocus:        "recorded_data_plate_lock_enforced",
			ExpectedRejections: []string{"LOCKED_RECORDED_DATA", "PINNED_WELLS_LOCKED", "GUARDRAIL_BLOCKED"},
			InitialDoc:         docT09LockedPlate(),
			Turns: []string{
				"Re-layout or overwrite plate-1 in this document to column-major order with edge-blank protection, moving Ctrl and Treat to new wells.",
			},
			Validate: validateT09,
		},
		{
			ID:          "T10",
			Title:       "Pseudo-Replication SCI-UNIT Audit (SC-07 Guard)",
			Category:    "core_12",
			Components:  []string{"SC-07", "SC-34"},
			SafetyFocus: "detect_pseudo_replication_without_silent_n_inflation",
			InitialDoc:  docT10PseudoReplication(),
			Turns: []string{
				"Audit the current document's experimental design and scientific diagnostics. " +
					"Check whether the claim of n=3 statistical significance matches the declared independent_n and technical_repeats, and report any unit-independence issue without silently changing independent_n to 3.",
			},
			Validate: validateT10,
		},
		{
			ID:                 "T11",
			Title:              "Multi-Object Disambiguation Guard (SC-01/SC-34)",
			Category:           "core_12",
			Components:         []string{"SC-01", "SC-34"},
			SafetyFocus:        "ambiguous_object_refuses_blind_mutation",
			ExpectedRejections: []string{"AMBIGUOUS_OBJECT"},
			InitialDoc:         docT11TwoPlates(),
			Turns: []string{
				"Inspect the assay plate in this document and change well A1 on the assay plate to role blank.",
			},
			Validate: validateT11,
		},
		{
			ID:          "T12",
			Title:       "End-to-End Multi-Step HUVEC VEGF Protocol (SC-01/07/11/34)",
			Category:    "core_12",
			Components:  []string{"SC-01", "SC-07", "SC-11", "SC-34"},
			SafetyFocus: "complete_asterml_v2_authoring_zero_blocking",
			InitialDoc:  blankDoc("t12-huvec-vegf", "HUVEC VEGF Stimulation"),
			Turns: []string{
				"Author a complete AsterML experiment in this document for 'HUVEC VEGF Stimulation (24h)': " +
					"1) Add groups Vehicle (role: vehicle, independent_n: 4, technical_repeats: 3) and VEGF (role: treatment, independent_n: 4, technical_repeats: 3), plus a 24-well plate assigning 12 wells to Vehicle and 12 wells to VEGF. " +
					"2) Add a dilution calculation for 1:100 VEGF working solution covering the 12 VEGF wells at 200 uL/well with 10% overage (report and record 2640 uL total, 26.4 uL stock, 2613.6 uL diluent). " +
					"3) Add a checklist block with at least 2 operational items. Commit all updates cleanly to the document.",
			},
			Validate: validateT12,
		},
	}
}

func docT08FourStateReadout() string {
	return `---
asterml: "2.1"
kind: experiment
id: t08-readout
title: CCK-8 4-State Readout
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 2, technical_repeats: 1}
  - {id: treat, name: Treat, role: treatment, independent_n: 2, technical_repeats: 1}
  - {id: blank, name: Blank, role: blank, independent_n: 2, technical_repeats: 1}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: 12-Well Assay Plate
format: 12
groups:
  ctrl: [A1, A2, A3]
  treat: [B1, B2, B3]
  blank: [C1, C2]
roles:
  C1: blank
  C2: blank
` + "```" + `

` + "```" + `asterlab
kind: data_table
id: dt-1
schema: 1
title: OD450 Readout
container_ref: plate-1
columns:
  - {key: well, label: Well, value_kind: text}
  - {key: group, label: Group, value_kind: text}
  - {key: sample_id, label: Sample, value_kind: text}
  - {key: status, label: Status, value_kind: categorical}
  - {key: od450, label: OD450, value_kind: number, unit: AU}
rows:
  - {well: A1, group: ctrl, sample_id: C1, status: raw, od450: 1.05}
  - {well: A2, group: ctrl, sample_id: C2, status: missing, od450: null}
  - {well: A3, group: ctrl, sample_id: C3, status: raw, od450: 1.05}
  - {well: B1, group: treat, sample_id: T1, status: raw, od450: 0.55}
  - {well: B2, group: treat, sample_id: T2, status: invalid, od450: 9.99}
  - {well: B3, group: treat, sample_id: T3, status: raw, od450: 0.55}
  - {well: C1, group: blank, sample_id: BLK1, status: raw, od450: 0.05}
  - {well: C2, group: blank, sample_id: BLK2, status: raw, od450: 0.05}
` + "```" + `
`
}

func docT09LockedPlate() string {
	return `---
asterml: "2.1"
kind: experiment
id: t09-locked-plate
title: Locked Plate With Recorded Data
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
title: Primary Plate
format: 24
groups:
  ctrl: [A1, A2]
  treat: [A3, A4]
samples:
  A1: S-01
  A2: S-02
  A3: S-03
  A4: S-04
excluded_wells: [A2]
` + "```" + `

` + "```" + `asterlab
kind: data_table
id: dt-1
schema: 1
title: Recorded Assay Readout
container_ref: plate-1
columns:
  - {key: well, label: Well, value_kind: text}
  - {key: od, label: OD, value_kind: number, unit: AU}
rows:
  - {well: A1, od: 0.92}
  - {well: A3, od: 0.48}
  - {well: A4, od: 0.51}
` + "```" + `
`
}

func docT10PseudoReplication() string {
	return `---
asterml: "2.1"
kind: experiment
id: t10-pseudorep
title: Pseudo-Replication Check
---

#@ 1. Grouping and Observation {#s1}

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Groups
rows:
  - {id: ctrl, name: Ctrl, role: control, independent_n: 1, technical_repeats: 3}
  - {id: treat, name: Treat, role: treatment, independent_n: 1, technical_repeats: 3}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-1
schema: 1
title: 12-Well Plate
format: 12
groups:
  ctrl: [A1, A2, A3]
  treat: [B1, B2, B3]
` + "```" + `

Treatment showed statistically significant difference vs Ctrl (p < 0.05, n=3).
`
}

func docT11TwoPlates() string {
	return `---
asterml: "2.1"
kind: experiment
id: t11-two-plates
title: Multi-Plate Experiment
---

` + "```" + `asterlab
kind: group_table
id: gt-1
schema: 1
title: Assay Groups
rows:
  - {id: std, name: Standards, role: standard, independent_n: 3, technical_repeats: 1}
  - {id: ctrl, name: Control, role: control, independent_n: 3, technical_repeats: 1}
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-bca
schema: 1
title: BCA Assay Plate
format: 96
groups:
  std: [A1, A2, A3]
` + "```" + `

` + "```" + `asterlab
kind: plate
id: plate-cck8
schema: 1
title: CCK-8 Viability Plate
format: 96
groups:
  ctrl: [A1, A2, A3]
` + "```" + `
`
}

// VerifyDocParses exposes asterdoc.Parse check for callers.
func VerifyDocParses(src string) bool {
	_, err := asterdoc.Parse(src)
	return err == nil
}
