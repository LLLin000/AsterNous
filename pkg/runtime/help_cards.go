package runtime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

func marshalHelpJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// CardHelpSpec documents one native chat visual card kind rendered by
// AsterCore/vizui/chatfence. Every YAML key and action matches
// AsterCore/vizui/chatfence/{chatfence.go,visuals.go,global_cards.go}.
type CardHelpSpec struct {
	Kind           string   `json:"kind"`
	Scope          string   `json:"scope,omitempty"`
	Aliases        []string `json:"aliases,omitempty"`
	Fence          string   `json:"fence"`
	Purpose        string   `json:"purpose"`
	RequiredFields []string `json:"required_fields"`
	OptionalFields []string `json:"optional_fields,omitempty"`
	CardActions    []string `json:"card_actions"`
	Template       string   `json:"template"`
}

var chatOnlyCardKinds = []string{
	"protocol_brief", "vivarium", "krt_table", "antibody",
	"calendar_agenda", "mass_volume", "ratio_dilution", "timer_plan",
}

var builtinCardSpecs = []CardHelpSpec{
	{
		Kind:           "plate_layout",
		Scope:          "chat_card",
		Aliases:        []string{"plate", "plate_map"},
		Fence:          "asterlab",
		Purpose:        "Miniature 6/12/24/48/96-well plate grid with KPI strip and optional PBS edge moat.",
		RequiredFields: []string{"kind", "format (6|12|24|48|96)"},
		OptionalFields: []string{"title", "mode (edge_pbs_moat|standard)", "replicates", "overage_pct", "groups"},
		CardActions:    []string{"插入笔记 (inserts fenced block into active .md)"},
		Template: "```asterlab\n" +
			"kind: plate_layout\n" +
			"title: 96孔板 CCK-8 铺板方案\n" +
			"format: 96\n" +
			"mode: edge_pbs_moat\n" +
			"replicates: 4\n" +
			"overage_pct: 10\n" +
			"groups:\n" +
			"  - Blank\n" +
			"  - Vehicle\n" +
			"  - Treated\n" +
			"```",
	},
	{
		Kind:           "ratio_dilution",
		Scope:          "chat_only",
		Aliases:        []string{"mastermix", "ratio_prep", "solution_prep"},
		Fence:          "asterlab",
		Purpose:        "Chat-only liquid stock:diluent 1:N ratio bar and scimath-computed working volume KPIs (for liquid stocks; use mass_volume for w/v solids).",
		RequiredFields: []string{"kind", "ratio_denom (>=1)", "volume_per_target_ul (or volume_per_well_ul)", "target_count (or wells)"},
		OptionalFields: []string{"title", "overage_pct (default 10)", "stock_name", "diluent_name"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"kind: ratio_dilution\n" +
			"title: Ki67 一抗工作液 (1:200)\n" +
			"ratio_denom: 200\n" +
			"volume_per_target_ul: 200\n" +
			"target_count: 12\n" +
			"overage_pct: 10\n" +
			"stock_name: Ki67 原液\n" +
			"diluent_name: 1% BSA/PBST\n" +
			"```",
	},
	{
		Kind:           "mass_volume",
		Scope:          "chat_only",
		Aliases:        []string{"solid_prep", "wv_prep", "weigh_prep"},
		Fence:          "asterlab",
		Purpose:        "Chat-only solid mass-volume (w/v % or mg/mL) weighing & solvent prep card (never uses liquid 1:N ratio).",
		RequiredFields: []string{"kind", "solute (e.g. BSA)", "final_volume", "volume_unit (mL|µL|L)", "target_pct (w/v %) or target_conc + target_unit"},
		OptionalFields: []string{"title", "mass_needed", "mass_unit (g|mg|µg)", "solvent (e.g. TBST)", "overage_pct", "storage", "notes"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"kind: mass_volume\n" +
			"title: 5% BSA 封闭液配制 (w/v)\n" +
			"solute: BSA 干粉\n" +
			"solvent: 1× TBST\n" +
			"target_pct: 5\n" +
			"final_volume: 44\n" +
			"volume_unit: mL\n" +
			"mass_needed: 2.2\n" +
			"mass_unit: g\n" +
			"overage_pct: 10\n" +
			"storage: 4°C 避光保存\n" +
			"notes:\n" +
			"  - 先加约 80% 体积 TBST 充分溶解后再定容至 44 mL\n" +
			"```",
	},
	{
		Kind:           "serial_dilution",
		Scope:          "chat_card",
		Fence:          "asterlab",
		Purpose:        "Multi-step serial dilution gradient ladder with scimath transfer & total diluent KPIs.",
		RequiredFields: []string{"kind", "top_conc (>0)", "dilution_factor (>1)", "steps (2..12)"},
		OptionalFields: []string{"title", "conc_unit (or unit, default µg/mL)", "target_step_volume_ul (or step_volume_ul, default 100)", "dead_volume_ul", "replicates"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"kind: serial_dilution\n" +
			"title: 药物 3 倍梯度稀释\n" +
			"top_conc: 100\n" +
			"conc_unit: µM\n" +
			"dilution_factor: 3\n" +
			"steps: 8\n" +
			"target_step_volume_ul: 120\n" +
			"dead_volume_ul: 30\n" +
			"replicates: 3\n" +
			"```",
	},
	{
		Kind:           "schedule_calendar",
		Scope:          "chat_card",
		Aliases:        []string{"timeline", "schedule"},
		Fence:          "asterlab",
		Purpose:        "Multi-day protocol timeline with horizontal StepRail (D0..Dn) and clickable chronological rows.",
		RequiredFields: []string{"kind", "events (or steps|milestones|nodes): [{day_offset|day, title}]"},
		OptionalFields: []string{"title", "anchor_date (or start_date, YYYY-MM-DD)", "source_uri (default calendar://upcoming)", "events[].day_label", "events[].date", "events[].time (or start_time)", "events[].duration (or duration_min)", "events[].step_type (hands_on|incubation|checkpoint|milestone|vivarium|prep)", "events[].status (planned|active|done|shifted|blocked|skipped|draft)", "events[].uri"},
		CardActions:    []string{"打开日历 -> ui.open(source_uri|calendar://upcoming)", "click row -> ui.open(event.uri|source_uri)", "插入笔记"},
		Template: "```asterlab\n" +
			"kind: schedule_calendar\n" +
			"title: 多天免疫荧光实验节点\n" +
			"anchor_date: \"2026-12-26\"\n" +
			"source_uri: calendar://upcoming\n" +
			"events:\n" +
			"  - day_offset: 0\n" +
			"    time: \"09:30\"\n" +
			"    title: 铺板与贴壁培养\n" +
			"    duration_min: 45\n" +
			"    step_type: hands_on\n" +
			"    status: active\n" +
			"  - day_offset: 1\n" +
			"    time: \"10:00\"\n" +
			"    title: 一抗 4°C 过夜孵育\n" +
			"    duration: overnight\n" +
			"    step_type: incubation\n" +
			"    status: planned\n" +
			"```",
	},
	{
		Kind:           "calendar_agenda",
		Scope:          "chat_only",
		Aliases:        []string{"calendar"},
		Fence:          "asterlab",
		Purpose:        "Chat-only circadian 08:00–22:00 day-grouped agenda with proportional time bars and automatic same-day overlap highlighting.",
		RequiredFields: []string{"kind", "events (or days: [{date, events}]) with date + title + start_time/start_hour + end_time/end_hour"},
		OptionalFields: []string{"title", "window_start_hour (default 8)", "window_end_hour (default 22)", "source_uri (default calendar://upcoming)", "events[].weekday", "events[].domain (experiment|vivarium|reagent|equipment|meeting)", "events[].overlap (bool, also auto-detected)", "events[].overlap_note (or conflict_note|note)", "events[].uri"},
		CardActions:    []string{"打开日历 -> ui.open(source_uri|calendar://upcoming)", "click row -> ui.open(event.uri|source_uri)"},
		Template: "```asterlab\n" +
			"kind: calendar_agenda\n" +
			"title: 周末实验日程冲突检查\n" +
			"window_start_hour: 8\n" +
			"window_end_hour: 22\n" +
			"source_uri: calendar://events?date=2026-12-26..2026-12-27\n" +
			"events:\n" +
			"  - date: \"2026-12-26\"\n" +
			"    title: 细胞换液与加药\n" +
			"    start_time: \"10:00\"\n" +
			"    end_time: \"11:30\"\n" +
			"    domain: experiment\n" +
			"  - date: \"2026-12-26\"\n" +
			"    title: 共聚焦显微镜预约\n" +
			"    start_time: \"11:00\"\n" +
			"    end_time: \"12:30\"\n" +
			"    domain: equipment\n" +
			"    overlap_note: 与加药时段重叠 30 min\n" +
			"```",
	},
	{
		Kind:           "antibody",
		Scope:          "chat_only",
		Aliases:        []string{"datasheet", "reagent_card"},
		Fence:          "asterlab",
		Purpose:        "Chat-only editorial antibody/reagent datasheet card with brand/cat#/RRID pills, 2x2 spec grid, application dilution chips, and bench notes.",
		RequiredFields: []string{"kind", "at least one of: brand, catalog_no, rrid, applications, notes"},
		OptionalFields: []string{"title (or name)", "brand (or vendor|manufacturer)", "catalog_no (or catalog|cat_no|sku)", "rrid", "clone (or clonality)", "storage (or storage_temp)", "host", "reactivity (or species_reactivity)", "mw (or predicted_mw)", "size (or spec)", "concentration (or conc)", "lot (or batch)", "applications (map {IF: 1:200} or list [{app, dilution}])", "antigen_retrieval", "blocking", "caution", "notes (or bench_notes|tips)", "source_url (or product_url|url)", "source_uri"},
		CardActions:    []string{"收入储藏室 -> ui.prefill_new(pantry://items, {from_reagent, name, catalog_no, vendor})", "原始说明书 -> ui.open(source_url)"},
		Template: "```asterlab\n" +
			"kind: antibody\n" +
			"title: Anti-Ki67 兔多抗\n" +
			"brand: Abcam\n" +
			"catalog_no: ab15580\n" +
			"rrid: AB_443209\n" +
			"clone: polyclonal\n" +
			"host: rabbit\n" +
			"reactivity: mouse, human, rat\n" +
			"mw: 359 kDa\n" +
			"storage: -20°C\n" +
			"source_uri: reagent://ab15580\n" +
			"applications:\n" +
			"  IF: \"1:200\"\n" +
			"  IHC-P: \"1:500\"\n" +
			"notes:\n" +
			"  - 避光分装保存，避免反复冻融\n" +
			"```",
	},
	{
		Kind:           "protocol_brief",
		Scope:          "chat_only",
		Aliases:        []string{"design_note"},
		Fence:          "asterlab",
		Purpose:        "Chat-only structured experimental design brief (NEVER write protocol_brief into .md files; use pure # / ## / ### Markdown there).",
		RequiredFields: []string{"kind", "objective (or summary|goal) and/or sections: [{title, items}]"},
		OptionalFields: []string{"title", "tags (or badges)", "sections[].items (or points|bullets|content)"},
		CardActions:    []string{"chat display only (write pure Markdown headings into .md)"},
		Template: "```asterlab\n" +
			"kind: protocol_brief\n" +
			"title: 免疫荧光实验设计摘要\n" +
			"objective: 评估药物处理 48 h 后细胞增殖指标 Ki67 阳性率。\n" +
			"tags: [IF, Ki67, n=3]\n" +
			"sections:\n" +
			"  - title: 关键质控\n" +
			"    items:\n" +
			"      - 设置仅二抗阴性对照排除非特异荧光\n" +
			"      - 每组至少采集 5 个随机视野\n" +
			"```",
	},
	{
		Kind:           "vivarium",
		Scope:          "chat_only",
		Aliases:        []string{"animal_cohort", "vivarium_select"},
		Fence:          "asterlab",
		Purpose:        "Chat-only animal cage screening cohort card with filter chips, per-cage individual male/female dot arrays (GB 14925 capacity), and IACUC status.",
		RequiredFields: []string{"kind", "cages (or items|results): [{cage_code, strain, male_count|female_count|count}]"},
		OptionalFields: []string{"title", "source_uri (default vivarium://cages/<codes>)", "filter_tags (or strain/sex/age_wk/grade)", "grade", "iacuc_id", "iacuc_status (valid|expiring)", "total_animals", "total_cages", "cages[].species", "cages[].room", "cages[].rack_pos", "cages[].genotype", "cages[].age_wk", "cages[].weight_g", "cages[].capacity (default 5)", "cages[].uri"},
		CardActions:    []string{"高亮选中 -> ui.select(source_uri, {cages: [...]})", "打开动物房 -> ui.open(vivarium://cages)", "click cage -> ui.open(cage.uri)"},
		Template: "```asterlab\n" +
			"kind: vivarium\n" +
			"title: SPF 雄性 C57BL/6J 筛选结果\n" +
			"grade: SPF\n" +
			"filter_tags: [SPF, C57BL/6J, 雄性, 8-10周]\n" +
			"iacuc_id: IACUC-2026-042\n" +
			"iacuc_status: valid\n" +
			"source_uri: vivarium://cages/C-101,C-102\n" +
			"cages:\n" +
			"  - cage_code: C-101\n" +
			"    room: SPF-B2\n" +
			"    rack_pos: R1-A2\n" +
			"    strain: C57BL/6J\n" +
			"    age_wk: 8\n" +
			"    weight_g: 23.4\n" +
			"    male_count: 4\n" +
			"    female_count: 0\n" +
			"    capacity: 5\n" +
			"```",
	},
	{
		Kind:           "timer_plan",
		Scope:          "chat_only",
		Fence:          "asterlab",
		Purpose:        "Chat-only segmented bench timer plan strictly separating Hands-On operation from Incubation/Wait (Iron Law #3).",
		RequiredFields: []string{"kind", "steps (or segments|phases): [{title, duration_min|duration, mode}]"},
		OptionalFields: []string{"title", "source_uri (default timer://bench)", "steps[].mode (hands_on vs incubation|wait)", "steps[].temp"},
		CardActions:    []string{"启动计时器 -> timer.start(source_uri|timer://bench, {title, steps, total_min})", "插入笔记"},
		Template: "```asterlab\n" +
			"kind: timer_plan\n" +
			"title: CCK-8 加药与孵育分段计时\n" +
			"source_uri: timer://bench\n" +
			"steps:\n" +
			"  - title: 避光加入 CCK-8 试剂\n" +
			"    duration_min: 10\n" +
			"    mode: hands_on\n" +
			"  - title: 37°C 培养箱孵育\n" +
			"    duration_min: 120\n" +
			"    mode: incubation\n" +
			"    temp: 37°C\n" +
			"```",
	},
	{
		Kind:           "krt_table",
		Scope:          "chat_only",
		Fence:          "asterlab",
		Purpose:        "Chat-only STAR Methods Key Resources Table (4-column bordered table with automatic missing-RRID / vendor warning pills).",
		RequiredFields: []string{"kind", "rows (or items|resources): [{category, name, vendor, catalog_no, rrid}]"},
		OptionalFields: []string{"title", "source_uri (default krt://rows)"},
		CardActions:    []string{"打开 KRT -> ui.open(source_uri|krt://rows)"},
		Template: "```asterlab\n" +
			"kind: krt_table\n" +
			"title: 关键资源表 (KRT)\n" +
			"source_uri: krt://rows\n" +
			"rows:\n" +
			"  - category: antibody\n" +
			"    name: Anti-Ki67\n" +
			"    vendor: Abcam\n" +
			"    catalog_no: ab15580\n" +
			"    rrid: AB_443209\n" +
			"```",
	},
}

var builtinNativeFenceSpecs = []CardHelpSpec{
	{
		Kind:           "svg",
		Fence:          "svg",
		Purpose:        "Native GPU vector figure/schematic with auto light backdrop in dark mode.",
		RequiredFields: []string{"<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 W H\">...</svg>"},
		CardActions:    []string{"放大 (zoom modal)", "源码/预览 toggle", "复制"},
		Template: "```svg\n" +
			"<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 320 120\">\n" +
			"  <rect x=\"12\" y=\"24\" width=\"110\" height=\"64\" rx=\"8\" fill=\"none\" stroke=\"#334155\" stroke-width=\"2\"/>\n" +
			"  <text x=\"67\" y=\"60\" text-anchor=\"middle\" font-size=\"13\" fill=\"#0f172a\">Sample</text>\n" +
			"</svg>\n" +
			"```",
	},
	{
		Kind:           "diff",
		Fence:          "diff",
		Purpose:        "Semantic unified diff block rendered via native editor.DiffView.",
		RequiredFields: []string{"unified diff hunks (--- a/file, +++ b/file, @@ ... @@, -old, +new)"},
		CardActions:    []string{"源码/预览 toggle", "复制"},
		Template: "```diff\n" +
			"--- a/protocol.md\n" +
			"+++ b/protocol.md\n" +
			"@@ -1,2 +1,2 @@\n" +
			"-replicates: 3\n" +
			"+replicates: 4\n" +
			"```",
	},
	{
		Kind:           "csv",
		Aliases:        []string{"tsv"},
		Fence:          "csv",
		Purpose:        "Compact bordered tabular preview (up to 20 rows × 12 cols inline; switch to Source for full data).",
		RequiredFields: []string{"header row + comma-separated (csv) or tab-separated (tsv) rows"},
		CardActions:    []string{"源码/预览 toggle", "复制"},
		Template: "```csv\n" +
			"Group,Well,OD450\n" +
			"Control,B2,0.842\n" +
			"Treated,C2,0.415\n" +
			"```",
	},
	{
		Kind:           "mermaid",
		Aliases:        []string{"mmd", "sankey", "radar"},
		Fence:          "mermaid",
		Purpose:        "Native GPU Mermaid (22+ kinds; non-quantitative XC-2026-007, else workflow_dag/qc_gate).",
		RequiredFields: []string{"valid header + body across flowchart, sequence, state, gantt, pie, mindmap, class, er, timeline, xychart-beta, quadrantChart, gitGraph, sankey-beta, radar-beta, treemap-beta, journey, kanban, block-beta, architecture-beta, packet-beta, C4*, requirementDiagram (check via act mermaid.validate)"},
		OptionalFields: []string{"theme (light|warm|dark|oled)", "container_width (auto-flips LR/RL->TD below 540px)"},
		CardActions:    []string{"悬停路径高亮", "缩放/重置", "自动适配↔锁定横向", "复制 SVG/PNG", "源码/图形 toggle", "插入笔记"},
		Template: "```mermaid\n" +
			"flowchart LR\n" +
			"  A[\"样本接收\"] --> B[\"质控筛选\"]\n" +
			"  B --> C[\"上机检测\"]\n" +
			"```",
	},
}

// builtinMinimalBlockSpecs documents XC-2026-013 minimal notebook YAML blocks
// served via help://cards/<kind> without bloating the 1-screen help://cards index.
var builtinMinimalBlockSpecs = []CardHelpSpec{
	{
		Kind:           "centrifuge",
		Aliases:        []string{"rcf", "rpm"},
		Fence:          "asterlab",
		Purpose:        "Minimal SC-15 bidirectional RPM <-> ×g block (zero formula/result_unit boilerplate).",
		RequiredFields: []string{"kind: calculator", "id", "schema: 1", "mode: centrifuge", "rotor (f45|a462|fa45|a2mtp) or r_mm", "rcf OR rpm"},
		OptionalFields: []string{"title", "temp_c", "duration_min", "max_rotor_rpm", "max_rotor_rcf"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"id: cent-min-1\n" +
			"kind: calculator\n" +
			"schema: 1\n" +
			"mode: centrifuge\n" +
			"rotor: f45\n" +
			"rcf: 12000\n" +
			"temp_c: 4\n" +
			"duration_min: 15\n" +
			"```",
	},
	{
		Kind:           "molarity",
		Aliases:        []string{"molar_prep"},
		Fence:          "asterlab",
		Purpose:        "Minimal SC-16 molar/mass-volume block (mode inferred from filled target field).",
		RequiredFields: []string{"kind: calculator", "id", "schema: 1", "mode: molarity", "solute (NaCl|Tris|BSA|EtOH) or mw", "vol_ml", "one of conc_mm|mass_mg|percent_wv|conc_mg_ml"},
		OptionalFields: []string{"title", "purity_pct", "salt_factor", "density_g_ml"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"id: mol-min-1\n" +
			"kind: calculator\n" +
			"schema: 1\n" +
			"mode: molarity\n" +
			"solute: NaCl\n" +
			"vol_ml: 500\n" +
			"conc_mm: 150\n" +
			"```",
	},
	{
		Kind:           "group_mastermix",
		Aliases:        []string{"mm"},
		Fence:          "asterlab",
		Purpose:        "Minimal SC-12 pooled Master Mix block (comp_mode inferred from unit/role; single source of truth).",
		RequiredFields: []string{"kind: calculator", "id", "schema: 1", "mode: group_mastermix", "reaction_count (or plate_ref)", "reaction_vol_ul", "components"},
		OptionalFields: []string{"title", "overage_pct (default 10)"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"id: mm-min-1\n" +
			"kind: calculator\n" +
			"schema: 1\n" +
			"mode: group_mastermix\n" +
			"reaction_count: 16\n" +
			"reaction_vol_ul: 20\n" +
			"overage_pct: 10\n" +
			"components:\n" +
			"  - {name: 2X SYBR Mix, stock: 2, target: 1, unit: X}\n" +
			"  - {name: RNase-free Water, role: water}\n" +
			"```",
	},
	{
		Kind:           "reagent_budget",
		Aliases:        []string{"budget"},
		Fence:          "asterlab",
		Purpose:        "Minimal SC-17 stock sufficiency table (default columns auto-injected; stock_unit preserved).",
		RequiredFields: []string{"kind: data_table", "id", "schema: 1", "schema_id: reagent_budget", "rows"},
		OptionalFields: []string{"title"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"id: bud-min-1\n" +
			"kind: data_table\n" +
			"schema: 1\n" +
			"schema_id: reagent_budget\n" +
			"rows:\n" +
			"  - {name: PBS, required_qty: 50, unit: mL, available_stock: 0.25, stock_unit: L}\n" +
			"```",
	},
	{
		Kind:           "aliquot_transfer",
		Aliases:        []string{"aliquot"},
		Fence:          "asterlab",
		Purpose:        "Minimal SC-19 1->N aliquot transfer table (default columns auto-injected; dest_count derived from dest_ids).",
		RequiredFields: []string{"kind: data_table", "id", "schema: 1", "schema_id: aliquot_transfer", "rows"},
		OptionalFields: []string{"title", "source_ref"},
		CardActions:    []string{"插入笔记"},
		Template: "```asterlab\n" +
			"id: aliq-min-1\n" +
			"kind: data_table\n" +
			"schema: 1\n" +
			"schema_id: aliquot_transfer\n" +
			"rows:\n" +
			"  - {source_id: Lysate-WT-1, stock_vol_ul: 300, dead_vol_ul: 15, aliquot_vol_ul: 80, dest_ids: [WT-A, WT-B, WT-C]}\n" +
			"```",
	},
}

func lookupCardSpec(kind string) (CardHelpSpec, bool) {
	q := strings.ToLower(strings.TrimSpace(kind))
	if q == "" {
		return CardHelpSpec{}, false
	}
	for _, list := range [][]CardHelpSpec{builtinCardSpecs, builtinNativeFenceSpecs, builtinMinimalBlockSpecs} {
		for _, sp := range list {
			if sp.Kind == q {
				return sp, true
			}
			for _, al := range sp.Aliases {
				if al == q {
					return sp, true
				}
			}
		}
	}
	return CardHelpSpec{}, false
}

func allCardKindNames() []string {
	out := make([]string, 0, len(builtinCardSpecs)+len(builtinNativeFenceSpecs))
	for _, sp := range builtinCardSpecs {
		out = append(out, sp.Kind)
	}
	for _, sp := range builtinNativeFenceSpecs {
		out = append(out, sp.Kind)
	}
	return out
}

// RenderHelpCardsIndex returns a compact 1-screen index of all native
// ```asterlab visual card kinds plus svg/diff/csv fences, clearly separating
// chat-only visual cards from .md notebook syntax.
func RenderHelpCardsIndex() (string, error) {
	type cardSummary struct {
		Kind    string   `json:"kind"`
		Scope   string   `json:"scope,omitempty"`
		Aliases []string `json:"aliases,omitempty"`
		Purpose string   `json:"purpose"`
	}
	asterlabCards := make([]cardSummary, 0, len(builtinCardSpecs))
	for _, sp := range builtinCardSpecs {
		asterlabCards = append(asterlabCards, cardSummary{
			Kind:    sp.Kind,
			Scope:   sp.Scope,
			Aliases: sp.Aliases,
			Purpose: sp.Purpose,
		})
	}
	nativeFences := make([]cardSummary, 0, len(builtinNativeFenceSpecs))
	for _, sp := range builtinNativeFenceSpecs {
		nativeFences = append(nativeFences, cardSummary{
			Kind:    sp.Kind,
			Aliases: sp.Aliases,
			Purpose: sp.Purpose,
		})
	}
	return marshalHelpJSON(map[string]any{
		"uri":             "help://cards",
		"hint":            `read("help://cards/<kind>") for YAML template & actions`,
		"chat_only_cards": chatOnlyCardKinds,
		"asterml_syntax":  `Notebooks (.md): # / ## / ### are outline only (no heading-kb). Steps use <step day="0" at="09:00" duration="30m" mode="hands_on|wait">...</step> (attrs optional; inherit day); frontmatter date/start_time/duration (e.g. 14d). Registered asterdoc modules (plate, calculator, timer, checklist, data_table, group_table, param_table, readout, figure, step, workflow, material, sample, assay, experiment, reference) need id:+schema: 1. Never write chat-only cards (e.g. protocol_brief) into .md.`,
		"asterlab_cards":  asterlabCards,
		"native_fences":   nativeFences,
	})
}

// RenderHelpCardDetail returns the exact YAML template, fields, and actions for kind.
func RenderHelpCardDetail(kind string) (string, error) {
	q := strings.ToLower(strings.TrimSpace(kind))
	if q == "" || q == "index" || q == "all" {
		return RenderHelpCardsIndex()
	}
	sp, ok := lookupCardSpec(q)
	if !ok {
		return "", codedErr(
			"UNKNOWN_CARD_KIND",
			fmt.Sprintf("unknown card kind %q", kind),
			fmt.Sprintf("valid kinds: %s | call read(\"help://cards\") for overview", strings.Join(allCardKindNames(), ", ")),
		)
	}
	payload := map[string]any{
		"uri":  "help://cards/" + sp.Kind,
		"card": sp,
	}
	if sp.Scope == "chat_only" {
		payload["asterml_warning"] = fmt.Sprintf(
			"Chat-only visual card: render ```asterlab kind: %s in chat replies ONLY. NEVER write %s@1 into .md files; notebooks use pure # / ## / ### Markdown outline + paired <step ...>...</step> + registered asterdoc modules with id: and schema: 1.",
			sp.Kind, sp.Kind,
		)
	}
	return marshalHelpJSON(payload)
}

// RenderHelpURIs returns the compact 5-selector + filter micro-grammar cheat-sheet
// aligned with pkg/host/uri.go.
func RenderHelpURIs() (string, error) {
	return marshalHelpJSON(map[string]any{
		"uri":     "help://uris",
		"grammar": "<scheme>://<selector>[?<filters>][#<anchor>]",
		"selectors": []map[string]string{
			{"kind": "collection", "pattern": "<scheme>://<plural>[?<filters>]", "example": "vivarium://cages?grade=SPF&sex=M&age_wk=8-10&sort=age_wk:asc&limit=30"},
			{"kind": "single", "pattern": "<scheme>://<singular>/<id>", "example": "vivarium://cage/C-104 | pantry://item/PN-012"},
			{"kind": "subresource", "pattern": "<scheme>://<singular>/<id>/<subresource>[/<slice>]", "example": "pantry://box/B-01/slots/A1..A6 | vivarium://cage/C-104/animals/1,2,4"},
			{"kind": "multi_id", "pattern": "<scheme>://<plural>/<id1>,<id2>", "example": "vivarium://cages/C-104,C-105"},
			{"kind": "selection", "pattern": "<scheme>://selection", "example": "vivarium://selection | pantry://selection"},
		},
		"filters": map[string]string{
			"AND":         "& separates clauses (grade=SPF&sex=M)",
			"OR":          "comma inside value (status=low,near_expiry | zone=-80,-20)",
			"NOT":         "!val or !=val (status=!archived | status!=retired)",
			"range":       "numeric min-max (age_wk=8-10) or lo..hi for dates/numbers/slots (date=2026-12-26..2026-12-27)",
			"comparators": ">=, <=, >, <, min_<field>=X, max_<field>=Y (weight_g>=22&weight_g<=30)",
			"search":      "q=<substring>",
			"sort":        "sort=field:asc|desc or sort=-field",
			"paging":      "limit=<N> (default 30), offset=<N>",
			"projection":  "view=compact|full, group_by=<field>, count_only=true",
		},
		"nouns": map[string]string{
			"vivarium": "cages / cage",
			"pantry":   "items / item, boxes / box",
			"calendar": "events / event (calendar.create_event with experiment_ref appends <step> to that .md doc)",
			"gallery":  "photos / photo (import vault image via act gallery.import -> gallery://photos)",
			"krt":      "rows / row (also krt://, krt://all, krt://table)",
			"timer":    "timers / timer",
			"run":      "runs / run, steps / step",
			"vault":    "files / file (.md scientific notebooks), assets / asset (import data via act vault.import_asset)",
			"cfg":      "settings / setting, keys / key",
		},
	})
}

// RenderHelpEdit returns an ultra-concise cheat-sheet for OMP-aligned `edit`
// (replace mode + hashline patch mode) so models edit .md notebooks in 2 calls.
func RenderHelpEdit() (string, error) {
	guide := strings.Join([]string{
		"# edit() Guide (.md | Replace + Hashline)",
		`1. Read: read("asterml://current/raw") or read("vault://<path>.md") -> "[file#TAG]" + "N#HH| line".`,
		`2. Replace: edit({uri:"asterml://current", edits:[{old_text:"value: 3", new_text:"value: 4"}]}) (also vault://<path>.md).`,
		`3. Shorthand/append: edit({old_text:"...", new_text:"..."}) (old_text:"" appends; all:true replaces all).`,
		`4. Hashline patch: edit({uri:"asterml://current", patch:"[#TAG]\nPUT 14#a3:\n+value: 4\nPUT >$:\n+# Day 2\nCUT 20.=22"})`,
		`   Ops: PUT N:, PUT N.=M:, PUT <N:, PUT >N:, PUT >$:, CUT N.=M.`,
		`5. Structure: #/##/### are outline only (no heading-kb). Steps use <step day="0" at="09:00" duration="30m" mode="hands_on|wait">...</step> (attrs optional; inherit day); frontmatter date/start_time/duration (e.g. 14d). Use act("calendar.create_event",...,{experiment_ref:"<path>"}) to append <step> in-place (0 stray files).`,
		`6. Safety: validates asterlab YAML + SciGraph diagnostics through ApprovalGate + WAL.`,
	}, "\n")
	return marshalHelpJSON(map[string]any{
		"uri":   "help://edit",
		"guide": guide,
	})
}

// RenderHelpURI dispatches all progressive-disclosure help:// URIs:
//   - help://actions, help://actions/<domain>
//   - help://cards, help://cards/<kind>
//   - help://uris
//   - help://edit
func RenderHelpURI(uri string) (string, error) {
	trimmed := strings.TrimSpace(uri)
	rest := strings.Trim(strings.TrimPrefix(trimmed, "help://"), "/")
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		rest = strings.Trim(rest[:qIdx], "/")
	}
	low := strings.ToLower(rest)
	switch {
	case low == "" || low == "index":
		return marshalHelpJSON(map[string]any{
			"uri": "help://",
			"topics": []map[string]string{
				{"uri": "help://cards", "desc": "Index of 11 native ```asterlab visual cards + svg/diff/csv/mermaid"},
				{"uri": "help://cards/<kind>", "desc": "Exact YAML template, fields, and actions for one card kind"},
				{"uri": "help://actions", "desc": "Index of act() domains and verbs"},
				{"uri": "help://actions/<domain>", "desc": "Exact act() targets, params, and write tiers for one domain"},
				{"uri": "help://uris", "desc": "5-selector URI grammar and filter micro-grammar cheat-sheet"},
				{"uri": "help://edit", "desc": "Concise OMP replace & hashline patch syntax for edit()"},
			},
		})
	case low == "actions":
		return DefaultActionRegistry().HelpJSON("")
	case strings.HasPrefix(low, "actions/"):
		dom := strings.Trim(strings.TrimPrefix(rest, "actions/"), "/")
		return DefaultActionRegistry().HelpJSON(dom)
	case low == "cards":
		return RenderHelpCardsIndex()
	case strings.HasPrefix(low, "cards/"):
		kind := strings.Trim(strings.TrimPrefix(rest, "cards/"), "/")
		return RenderHelpCardDetail(kind)
	case low == "uris" || low == "uri":
		return RenderHelpURIs()
	case low == "edit":
		return RenderHelpEdit()
	default:
		return "", codedErr(
			"INVALID_URI",
			fmt.Sprintf("unsupported help URI %q", uri),
			`use read("help://cards"), read("help://cards/<kind>"), read("help://actions[/<domain>]"), read("help://uris"), or read("help://edit")`,
		)
	}
}
