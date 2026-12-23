package aci

import (
	"strings"

	"github.com/LLLin000/AsterCore/asterviz"
)

// CapabilityEntry follows the minimal capability registration contract
// in docs/engineering/parallel-tracks-guide.md §3.
type CapabilityEntry struct {
	ID          string   `json:"id"`
	Component   string   `json:"component"`
	Version     int      `json:"version"`
	Wave        string   `json:"wave,omitempty"`
	Preset      string   `json:"preset,omitempty"`
	Description string   `json:"description"`
	Operations  []string `json:"operations"`
	SchemaRef   string   `json:"schema_ref"`
	Supports    []string `json:"supports"`
	SearchTerms []string `json:"search_terms"`
	ToolNames   []string `json:"tool_names"`
}

// ToolCatalogEntry is the canonical, arm-invariant tool metadata shared by
// Arms B (ACIAll), C (ACIKeyword), and D (ACINLRouter) so tool descriptions
// and examples never diverge across experimental arms.
type ToolCatalogEntry struct {
	ToolName    string   `json:"tool_name"`
	Components  []string `json:"components"`
	Description string   `json:"description"`
	MutatesDoc  bool     `json:"mutates_doc"`
	SearchTerms []string `json:"search_terms"`
	Examples    []string `json:"examples"`
}

// Wave12Capabilities returns the authoritative Wave 1-2 capability registry
// for the 10 implemented scientific components (SC-01, SC-07, SC-11, SC-13,
// SC-14, SC-24, SC-25, SC-26, SC-28, SC-34).
func Wave12Capabilities() []CapabilityEntry {
	return []CapabilityEntry{
		{
			ID:          "plate.layout",
			Component:   "SC-01",
			Version:     1,
			Description: "Microplate / dish / 1D-rack / cohort spatial container layout with deterministic row/col well assignment, edge-evaporation PBS guard, pinned wells, and recorded-data lock.",
			Operations:  []string{"inspect", "create", "assign", "update"},
			SchemaRef:   "plate@1",
			Supports:    []string{"design", "reading", "run"},
			SearchTerms: []string{"plate", "microplate", "96-well", "384-well", "24-well", "12-well", "6-well", "dish", "rack_1d", "edge guard", "pbs", "wells", "孔板", "排板", "分孔", "边缘保护"},
			ToolNames:   []string{"create_plate", "assign_samples", "inspect_object"},
		},
		{
			ID:          "groups.control_design",
			Component:   "SC-07",
			Version:     1,
			Description: "Experimental groups & control role design separating biological replicates (independent_n) from technical replicates (technical_repeats) with SCI-UNIT pseudo-replication diagnostics.",
			Operations:  []string{"inspect", "create", "update"},
			SchemaRef:   "group_table@1",
			Supports:    []string{"design", "reading", "run"},
			SearchTerms: []string{"group", "control", "vehicle", "treatment", "independent_n", "technical_repeats", "pseudo-replication", "sci-unit", "分组", "对照", "伪重复", "独立样本量"},
			ToolNames:   []string{"assign_samples", "create_plate", "observe_workspace"},
		},
		{
			ID:          "math.ratio_and_c1v1_dilution",
			Component:   "SC-11",
			Version:     1,
			Description: "Deterministic 1:N ratio working solution and C1*V1=C2*V2 molarity/mass dilution calculator with UCUM unit conversion, impossible-dilution rejection, and <0.5 uL micro-pipette alerts.",
			Operations:  []string{"calculate", "draft", "commit"},
			SchemaRef:   "calculator@1",
			Supports:    []string{"design", "reading"},
			SearchTerms: []string{"dilution", "ratio", "1:N", "antibody", "c1v1", "working solution", "stock", "diluent", "overage", "配液", "稀释", "比例配液", "工作液", "抗体"},
			ToolNames:   []string{"prepare_solution"},
		},
		{
			ID:          "math.serial_dilution",
			Component:   "SC-13",
			Version:     1,
			Description: "Volume-conserving geometric serial dilution ladder planner (minimal_waste or equal_volume_discard) with dead volume, replicates, zero-blank step, and <2 uL pipette warnings.",
			Operations:  []string{"calculate", "draft", "commit"},
			SchemaRef:   "calculator@1",
			Supports:    []string{"design", "reading"},
			SearchTerms: []string{"serial dilution", "ladder", "fold", "ic50 prep", "minimal_waste", "equal_volume_discard", "梯度稀释", "倍比稀释", "连续稀释"},
			ToolNames:   []string{"serial_dilution"},
		},
		{
			ID:          "math.cell_seeding",
			Component:   "SC-14",
			Version:     1,
			Description: "Hemocytometer cell counting & plate cell-seeding suspension planner bound to OperationTargetRef (excluding blank/excluded wells), supporting waiting drafts when cell count is pending.",
			Operations:  []string{"calculate", "draft", "commit"},
			SchemaRef:   "calculator@1",
			Supports:    []string{"design", "reading"},
			SearchTerms: []string{"cell", "seeding", "hemocytometer", "count", "viability", "suspension", "cells/mL", "细胞计数", "铺板", "接种", "血球计数板"},
			ToolNames:   []string{"calculate_seeding"},
		},
		{
			ID:          "analysis.plate_heatmap_cck8",
			Component:   "SC-24",
			Version:     1,
			Description: "4-state plate readout analysis & CCK-8 viability summary (Raw/Missing/Invalid/Undetected/Excluded) with explicit blank subtraction and cross-plate sample linkage guard.",
			Operations:  []string{"analyze", "inspect"},
			SchemaRef:   "data_table@1",
			Supports:    []string{"reading", "run"},
			SearchTerms: []string{"plate heatmap", "cck8", "cck-8", "viability", "od450", "blank", "missing", "invalid", "孔板热图", "活率", "读数"},
			ToolNames:   []string{"analyze_readout"},
		},
		{
			ID:          "analysis.standard_curve",
			Component:   "SC-25",
			Version:     1,
			Description: "Calibration standard curve fitting (OLS, WLS 1/x, WLS 1/x^2, 4PL) and unknown sample back-calculation with LLOQ/ULOQ accepted range and out-of-range non-clamping flags.",
			Operations:  []string{"fit", "back_calculate", "draft", "commit"},
			SchemaRef:   "calculator@1",
			Supports:    []string{"reading", "run"},
			SearchTerms: []string{"standard curve", "bca", "elisa", "ols", "wls", "4pl", "calibration", "unknown", "lloq", "uloq", "标准曲线", "蛋白定量", "反算"},
			ToolNames:   []string{"fit_standard_curve"},
		},
		{
			ID:          "analysis.dose_response_and_qpcr",
			Component:   "SC-26",
			Version:     1,
			Description: "4PL dose-response IC50 fitting with identifiability/flat-curve guards, RT-qPCR 2^-ddCt relative quantification, and kinetic time-series aggregation.",
			Operations:  []string{"analyze", "fit"},
			SchemaRef:   "readout@1",
			Supports:    []string{"reading", "run"},
			SearchTerms: []string{"dose response", "ic50", "4pl", "qpcr", "ddct", "fold change", "time series", "剂量响应", "半数抑制浓度", "相对定量"},
			ToolNames:   []string{"analyze_readout"},
		},
		{
			ID:          "data.structured_table",
			Component:   "SC-28",
			Version:     1,
			Description: "Structured tabular data_table@1 management preserving explicit status states (raw, missing, invalid, undetected) without coercing missing observations to zero.",
			Operations:  []string{"inspect", "insert", "update", "analyze"},
			SchemaRef:   "data_table@1",
			Supports:    []string{"design", "reading", "run"},
			SearchTerms: []string{"data table", "table", "readout", "missing", "undetected", "数据表", "记录表", "缺失值"},
			ToolNames:   []string{"insert_component", "update_component", "analyze_readout"},
		},
		{
			ID:          "doc.editorial_modules",
			Component:   "SC-34",
			Version:     1,
			Description: "AsterML v2 document workspace inspection, step/param_table/checklist/timer/prose composition, targeted partial updates, and ModeLab execution guards.",
			Operations:  []string{"observe", "inspect", "insert", "update"},
			SchemaRef:   "step@1",
			Supports:    []string{"design", "reading", "run"},
			SearchTerms: []string{"asterml", "step", "checklist", "param_table", "timer", "prose", "diagnostics", "audit", "步骤", "检查清单", "参数表", "计时器", "文档"},
			ToolNames:   []string{"observe_workspace", "inspect_object", "insert_component", "update_component"},
		},
	}
}

// Wave36Capabilities returns the authoritative Wave 3-6 capability registrations
// wired directly from AsterCore/asterviz (total 24 additional capabilities, 34/34 overall).
func Wave36Capabilities() []CapabilityEntry {
	var out []CapabilityEntry
	appendRegs := func(wave string, regs []asterviz.ComponentCapabilityRegistration) {
		for _, r := range regs {
			preset := presetFromSchemaRef(r.SchemaRef)
			tools := toolNamesForCapability(r.SchemaRef, preset)
			terms := append([]string(nil), r.SearchTerms...)
			if preset != "" {
				terms = append(terms, preset)
			}
			out = append(out, CapabilityEntry{
				ID:          r.ID,
				Component:   r.Component,
				Version:     r.Version,
				Wave:        wave,
				Preset:      preset,
				Description: r.Description,
				Operations:  append([]string(nil), r.Operations...),
				SchemaRef:   r.SchemaRef,
				Supports:    append([]string(nil), r.Supports...),
				SearchTerms: terms,
				ToolNames:   tools,
			})
		}
	}
	appendRegs("3", asterviz.Wave3CapabilityRegistrations())
	appendRegs("4", asterviz.Wave4CapabilityRegistrations())
	appendRegs("5", asterviz.Wave5CapabilityRegistrations())
	appendRegs("6", asterviz.Wave6CapabilityRegistrations())
	return out
}

// AllCapabilities returns all 34 Wave 1-6 capabilities (10 Wave 1-2 + 24 Wave 3-6).
func AllCapabilities() []CapabilityEntry {
	w12 := Wave12Capabilities()
	for i := range w12 {
		w12[i].Wave = "1-2"
	}
	return append(w12, Wave36Capabilities()...)
}

func presetFromSchemaRef(schemaRef string) string {
	if idx := strings.IndexByte(schemaRef, '/'); idx >= 0 && idx+1 < len(schemaRef) {
		p := strings.TrimSpace(schemaRef[idx+1:])
		switch p {
		case "rack_1d":
			return "slide_rack"
		case "centrifuge":
			return "centrifuge_calc"
		case "molarity":
			return "molarity_calc"
		default:
			return p
		}
	}
	return ""
}

func toolNamesForCapability(schemaRef, preset string) []string {
	switch {
	case strings.HasPrefix(schemaRef, "plate@1/"):
		return []string{"create_plate", "insert_component", "update_component", "inspect_object"}
	case schemaRef == "data_table@1/group_compare":
		return []string{"insert_component", "update_component", "analyze_readout", "inspect_object"}
	case strings.HasPrefix(schemaRef, "calculator@1/"):
		return []string{"insert_component", "update_component", "calc", "inspect_object"}
	default:
		_ = preset
		return []string{"insert_component", "update_component", "inspect_object"}
	}
}

// ToolCatalog returns the 13 canonical Scientific ACI tools with arm-invariant
// descriptions, search terms, and short real JSON call examples.
func ToolCatalog() []ToolCatalogEntry {
	return []ToolCatalogEntry{
		{
			ToolName:    "observe_workspace",
			Components:  []string{"SC-34", "SC-01", "SC-07"},
			Description: "Inspect the active AsterML document structure, scientific object inventory (plates, groups, calculators, data tables, steps), active selection, and SciGraph / SCI-UNIT diagnostics.",
			SearchTerms: []string{"observe", "workspace", "outline", "objects", "diagnostics", "audit", "sci-unit", "pseudo-replication", "文档", "概览", "诊断", "检查"},
			Examples:    []string{`observe_workspace({})`},
		},
		{
			ToolName:    "inspect_object",
			Components:  []string{"SC-01", "SC-07", "SC-28", "SC-34"},
			Description: "Inspect a specific scientific object (plate, group_table, calculator, data_table, param_table, checklist, timer) by ID or title. Returns AMBIGUOUS_OBJECT with candidates if multiple objects match.",
			SearchTerms: []string{"inspect", "object", "plate", "table", "ambiguity", "lock", "查看", "检查对象", "详情"},
			Examples:    []string{`inspect_object({"object_id":"plate-1"})`, `inspect_object({"query":"assay plate"})`},
		},
		{
			ToolName:    "discover_tools",
			Components:  []string{"SC-01", "SC-07", "SC-11", "SC-13", "SC-14", "SC-24", "SC-25", "SC-26", "SC-28", "SC-34"},
			Description: "Search Wave 1-2 scientific capabilities, schemas, and real call examples. Advisory only: all scientific tools remain directly callable.",
			SearchTerms: []string{"discover", "search", "tools", "schema", "help", "catalog", "发现", "检索工具"},
			Examples:    []string{`discover_tools({"query":"standard curve BCA"})`},
		},
		{
			ToolName:    "discover_capabilities",
			Components:  []string{"SC-01", "SC-02", "SC-03", "SC-04", "SC-05", "SC-06", "SC-07", "SC-08", "SC-09", "SC-10", "SC-11", "SC-12", "SC-13", "SC-14", "SC-15", "SC-16", "SC-17", "SC-18", "SC-19", "SC-20", "SC-21", "SC-22", "SC-23", "SC-24", "SC-25", "SC-26", "SC-27", "SC-28", "SC-29", "SC-30", "SC-31", "SC-32", "SC-33", "SC-34"},
			Description: "Look up Wave 1-6 scientific capabilities (SC-01..SC-34), AsterML schema_ref, preset names, and insert/create JSON call examples on demand without bloating prompt context. Advisory only: core Wave 1-2 and all 4 legacy tools remain directly callable.",
			SearchTerms: []string{"wave 3", "wave 4", "wave 5", "wave 6", "capabilities", "preset", "histology", "slide rack", "gel lanes", "western blot", "thermocycler", "mastermix", "factorial", "dag", "aliquot", "qc gate", "cryo", "centrifuge", "molarity", "randomization", "能力发现", "预设"},
			Examples:    []string{`discover_capabilities({"query":"western blot membrane cut"})`, `discover_capabilities({"wave":"3"})`},
		},
		{
			ToolName:    "create_plate",
			Components:  []string{"SC-01", "SC-07"},
			Description: "Create a microplate/dish/rack_1d/cohort container in the document, optionally declaring experimental groups (with independent_n and technical_repeats) and computing deterministic row/col layout with optional outer-ring PBS edge_blank protection.",
			MutatesDoc:  true,
			SearchTerms: []string{"create plate", "96-well", "384-well", "24-well", "12-well", "6-well", "dish", "rack_1d", "edge_blank", "pbs", "新建孔板", "排板"},
			Examples:    []string{`create_plate({"title":"96-Well Plate","format":96,"edge_blank":true,"groups":[{"name":"Vehicle","role":"vehicle","independent_n":4,"technical_repeats":3,"wells_needed":12}]})`},
		},
		{
			ToolName:    "assign_samples",
			Components:  []string{"SC-01", "SC-07"},
			Description: "Create/update experimental groups and assign specific wells (or deterministic auto-layout) on an existing plate with optional role, sample_id, and orthogonal factors. Enforces recorded-data lock, pinned-well protection, ModeLab, and SCI-UNIT diagnostics.",
			MutatesDoc:  true,
			SearchTerms: []string{"assign samples", "assign wells", "group", "factors", "relayout", "pinned", "分配孔位", "分组", "正交因子"},
			Examples:    []string{`assign_samples({"plate_id":"plate-1","group_name":"Treat","group_role":"treatment","independent_n":4,"wells":["B2","B3","B4"],"role":"sample"})`},
		},
		{
			ToolName:    "calculate_seeding",
			Components:  []string{"SC-14"},
			Description: "Calculate hemocytometer cell concentration/viability and plate cell-seeding volumes bound to target wells or OperationTargetRef. If stock count is missing, returns draft_waiting_input without fabricating values. Defaults to chat_draft (set commit=true to write to document).",
			SearchTerms: []string{"cell seeding", "hemocytometer", "count cells", "viability", "suspension", "细胞接种", "细胞计数", "铺板"},
			Examples:    []string{`calculate_seeding({"target_cells_per_well":5000,"volume_per_well_ul":100,"target_well_count":18,"overage_pct":10,"square_counts":[42,48,45,45],"dead_counts":[2,3,2,3],"dilution_factor":2})`},
		},
		{
			ToolName:    "prepare_solution",
			Components:  []string{"SC-11"},
			Description: "Calculate 1:N simple ratio dilution or C1*V1=C2*V2 concentration dilution with UCUM unit conversion, target well count/OperationTargetRef binding, impossible-dilution rejection (never clamps negative diluent to 0), and <0.5 uL micro-pipette warnings.",
			SearchTerms: []string{"prepare solution", "ratio dilution", "c1v1", "antibody", "working solution", "stock", "diluent", "配液", "稀释", "工作液"},
			Examples:    []string{`prepare_solution({"mode":"ratio_dilution","ratio_denom":200,"volume_per_target_ul":100,"target_count":24,"overage_pct":10})`},
		},
		{
			ToolName:    "serial_dilution",
			Components:  []string{"SC-13"},
			Description: "Plan a volume-conserving geometric serial dilution ladder (minimal_waste or equal_volume_discard) from single-well volume, replicates per concentration, dead volume per step, optional 0-blank step, and <2 uL transfer warnings.",
			SearchTerms: []string{"serial dilution", "ladder", "fold", "minimal_waste", "equal_volume_discard", "梯度稀释", "倍比稀释"},
			Examples:    []string{`serial_dilution({"top_concentration":100,"concentration_unit":"uM","dilution_factor":2,"steps":6,"include_zero":true,"volume_per_well_ul":100,"replicates_per_concentration":3,"dead_volume_per_step_ul":50})`},
		},
		{
			ToolName:    "fit_standard_curve",
			Components:  []string{"SC-25"},
			Description: "Fit a calibration standard curve (ols, wls_1_x, wls_1_x2, or 4pl) and back-calculate unknown samples with accepted LLOQ/ULOQ range flags without clamping out-of-range unknowns.",
			SearchTerms: []string{"standard curve", "bca", "elisa", "ols", "wls", "4pl", "back calculate", "标准曲线", "蛋白定量"},
			Examples:    []string{`fit_standard_curve({"model":"ols","standards":[{"conc":0,"signal":0.085},{"conc":125,"signal":0.23}],"unknowns":[{"sample_id":"U1","signal":0.51}]})`},
		},
		{
			ToolName:    "analyze_readout",
			Components:  []string{"SC-24", "SC-26", "SC-28"},
			Description: "Analyze experimental readouts from inline data or a document data_table: CCK-8 viability (explicit blank_mode & sample_linkage), 4PL dose-response IC50, RT-qPCR 2^-ddCt, or 4-state plate heatmap (never coercing missing/invalid/undetected to 0).",
			SearchTerms: []string{"analyze readout", "cck8", "dose response", "ic50", "qpcr", "heatmap", "4-state", "读数分析", "热图", "活率", "半数抑制浓度"},
			Examples:    []string{`analyze_readout({"kind":"cck8","data_table_id":"dt-1","control_group":"ctrl","blank_mode":"group","blank_group":"blank"})`},
		},
		{
			ToolName:    "insert_component",
			Components:  []string{"SC-28", "SC-34"},
			Description: "Insert a structured AsterML v2 component (step, param_table, checklist, timer, data_table, group_table, calculator, prose, figure, attachment, subflow, plate) or Wave 3-6 preset into the document via astercmd and HarnessGate.",
			MutatesDoc:  true,
			SearchTerms: []string{"insert component", "step", "checklist", "timer", "param_table", "data_table", "preset", "插入模块", "步骤", "清单", "计时器"},
			Examples: []string{
				`insert_component({"kind":"timer","title":"Primary Ab 4C Incubation","props":{"mode":"countdown","duration":{"value":16,"unit":"h"}}})`,
				`insert_component({"kind":"param_table","title":"Incubation Params","props":{"rows":[{"key":"dilution","label":"Dilution","value":"1:200"},{"key":"temp","label":"Temperature","value":4,"unit":"°C"}]}})`,
				`insert_component({"kind":"checklist","title":"Prep Checklist","props":{"items":[{"id":"c1","label":"Equilibrate buffer","done":false}]}})`,
				`insert_component({"kind":"calculator","preset":"group_mastermix","title":"qPCR Master Mix"})`,
			},
		},
		{
			ToolName:    "update_component",
			Components:  []string{"SC-28", "SC-34"},
			Description: "Update fields on an existing module by module_id (or mark checklist/param_actual/plate_exclude in Lab Mode via lab_action) via astercmd and HarnessGate, preserving sibling Markdown prose and enforcing locks.",
			MutatesDoc:  true,
			SearchTerms: []string{"update component", "patch", "lab check", "param_actual", "exclude well", "更新模块", "修改参数", "打卡"},
			Examples: []string{
				`update_component({"module_id":"cl-1","lab_action":"lab.check","props":{"item_id":"chk-1","done":true}})`,
				`update_component({"module_id":"pt-1","props":{"rows":[{"key":"temp","label":"Temperature","value":37.5,"unit":"°C"}]}})`,
			},
		},
	}
}

func toolSearchTermMap() map[string]string {
	m := map[string]string{}
	for _, t := range ToolCatalog() {
		m[t.ToolName] = strings.Join(t.SearchTerms, " ") + " " + t.Description
	}
	return m
}

func toolExamplesByName(name string) []string {
	for _, t := range ToolCatalog() {
		if t.ToolName == name {
			return t.Examples
		}
	}
	return nil
}
