package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/host"
)

// ActionSpec declaratively describes one domain-scoped application control
// action executable via the `act(action, target, params)` primitive.
type ActionSpec struct {
	Action        string    `json:"action"`
	Domain        string    `json:"domain"`
	Description   string    `json:"description"`
	WriteTier     WriteTier `json:"write_tier"`
	ForceApproval bool      `json:"force_approval,omitempty"`
	TargetHint    string    `json:"target_hint,omitempty"`
	ParamsHint    string    `json:"params_hint,omitempty"`
}

// ActionRegistry is the canonical progressive-disclosure registry of all
// domain-scoped actions across AsterLab.
type ActionRegistry struct {
	ordered  []ActionSpec
	byAction map[string]ActionSpec
	byDomain map[string][]ActionSpec
	domains  []string
}

var defaultActionRegistry = buildDefaultActionRegistry()

// DefaultActionRegistry returns the authoritative registry of all domain-scoped
// `act(action, target, params)` verbs across vivarium, pantry, calendar,
// gallery, krt, timer, run, vault, ui, and cfg.
func DefaultActionRegistry() *ActionRegistry {
	return defaultActionRegistry
}

func buildDefaultActionRegistry() *ActionRegistry {
	specs := []ActionSpec{
		// --- vivarium (12 actions) ---
		{
			Action:      "vivarium.create",
			Domain:      "vivarium",
			Description: "Create a new animal cage / cohort record",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cages",
			ParamsHint:  "cage_code, species, strain, genotype, group, male_count, female_count, facility_grade, room, rack_pos, dob, iacuc_no, iacuc_expires_on",
		},
		{
			Action:      "vivarium.update",
			Domain:      "vivarium",
			Description: "Update cage metadata, status, group, room/rack, or health notes",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id>",
			ParamsHint:  "status, group, room, rack_pos, genotype, iacuc_no, iacuc_expires_on, health_notes, animal_ids",
		},
		{
			Action:        "vivarium.delete",
			Domain:        "vivarium",
			Description:   "Archive or remove a cage record (destructive; ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "vivarium://cage/<id>",
			ParamsHint:    "reason, hard_delete",
		},
		{
			Action:      "vivarium.split",
			Domain:      "vivarium",
			Description: "Split animals from an existing cage into a new cage",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id> or vivarium://cage/<id>/animals/<slice>",
			ParamsHint:  "new_cage_code, group, male_count, female_count, animal_ids, room, rack_pos",
		},
		{
			Action:      "vivarium.plan_batch",
			Domain:      "vivarium",
			Description: "Plan a GB14925-compliant multi-cage batch allocation",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cages",
			ParamsHint:  "species, strain, total_males, total_females, max_per_cage, room, prefix, iacuc_no",
		},
		{
			Action:      "vivarium.weigh",
			Domain:      "vivarium",
			Description: "Record cage or individual animal weights",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id> or vivarium://cage/<id>/animals/<slice>",
			ParamsHint:  "date, weight_g, weights (map[animal_id]float64), notes",
		},
		{
			Action:        "vivarium.attrition",
			Domain:        "vivarium",
			Description:   "Record animal attrition (euthanasia, death, transfer, exclusion; irreversible IACUC audit record, ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "vivarium://cage/<id> or vivarium://cage/<id>/animals/<slice>",
			ParamsHint:    "date, count (int, default 1), sex, animal_ids ([string] or string), reason, notes",
		},
		{
			Action:      "vivarium.apply_template",
			Domain:      "vivarium",
			Description: "Apply a milestone schedule template (e.g. quarantine, tumor, dosing) to a cage",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id>",
			ParamsHint:  "template, start_date",
		},
		{
			Action:      "vivarium.shift_milestones",
			Domain:      "vivarium",
			Description: "Shift scheduled cage milestones forward or backward by days",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id>/milestones",
			ParamsHint:  "delta_days, from_date, include_done",
		},
		{
			Action:      "vivarium.toggle_milestone",
			Domain:      "vivarium",
			Description: "Mark a cage milestone completed or pending",
			WriteTier:   WriteTierAuto,
			TargetHint:  "vivarium://cage/<id>/milestones",
			ParamsHint:  "milestone_id, title, done",
		},
		{
			Action:      "vivarium.assign_experiment",
			Domain:      "vivarium",
			Description: "Link one or more cages to an experiment .md document",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id> or vivarium://cages/<id1,id2>",
			ParamsHint:  "experiment_ref, status",
		},
		{
			Action:      "vivarium.harvest_to_cryobox",
			Domain:      "vivarium",
			Description: "Harvest animal tissue/samples into a pantry cryobox with full animal traceability",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vivarium://cage/<id> or vivarium://cage/<id>/animals/<slice>",
			ParamsHint:  "box_id, slots, tissue, sample_kind, cryo_medium, date, operator, notes",
		},

		// --- pantry (14 actions) ---
		{
			Action:      "pantry.upsert",
			Domain:      "pantry",
			Description: "Create or update a reagent/biosample item and its metadata",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://items or pantry://item/<id>",
			ParamsHint:  "name, vendor, location, catalog_no, lot_no, purchased_on, opened_on, expires_on, remaining_qty, qty_unit, low_stock_threshold, concentration, box_id, box_slot, notes",
		},
		{
			Action:      "pantry.batch_upsert",
			Domain:      "pantry",
			Description: "Batch create or update multiple reagent/biosample items",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://items",
			ParamsHint:  "items ([{id, name, vendor, location, catalog_no, lot_no, remaining_qty, qty_unit, ...}])",
		},
		{
			Action:        "pantry.delete",
			Domain:        "pantry",
			Description:   "Delete one or more pantry items (destructive; ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "pantry://item/<id> or pantry://items/<id1,id2>",
			ParamsHint:    "reason",
		},
		{
			Action:      "pantry.dispense",
			Domain:      "pantry",
			Description: "Deduct dispensed quantity and append a stock ledger entry",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://item/<id>",
			ParamsHint:  "qty, unit, experiment_ref, operator, note",
		},
		{
			Action:      "pantry.discard",
			Domain:      "pantry",
			Description: "Discard expired or compromised stock (partial when qty is specified, full otherwise) and record disposal in ledger",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://item/<id> or pantry://items/<id1,id2>",
			ParamsHint:  "qty (optional partial discard; omit to discard all), unit, reason, operator",
		},
		{
			Action:      "pantry.relocate",
			Domain:      "pantry",
			Description: "Move one or more pantry items to a new storage location/zone",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://item/<id>, pantry://items/<id1,id2>, or pantry://selection",
			ParamsHint:  "location, box_id, box_slot",
		},
		{
			Action:      "pantry.deplete",
			Domain:      "pantry",
			Description: "Mark one or more pantry items exhausted/depleted (remaining_qty=0)",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://item/<id>, pantry://items/<id1,id2>, or pantry://selection",
			ParamsHint:  "note",
		},
		{
			Action:      "pantry.attach_manual",
			Domain:      "pantry",
			Description: "Attach a datasheet/manual PDF or product URL to a pantry item",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://item/<id>",
			ParamsHint:  "title, path, url, kind",
		},
		{
			Action:      "pantry.box_upsert",
			Domain:      "pantry",
			Description: "Create or update a storage/cryo box layout",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://boxes or pantry://box/<id>",
			ParamsHint:  "name, kind, zone_key, shelf_pos, rows, cols, notes",
		},
		{
			Action:        "pantry.box_delete",
			Domain:        "pantry",
			Description:   "Delete an empty or targeted storage box (destructive; ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "pantry://box/<id>",
			ParamsHint:    "force",
		},
		{
			Action:      "pantry.place_slots",
			Domain:      "pantry",
			Description: "Assign a pantry item to one or more box grid slots",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://box/<id>/slots/<A1..A6>",
			ParamsHint:  "item_id, slots",
		},
		{
			Action:      "pantry.move_slot",
			Domain:      "pantry",
			Description: "Move a vial/aliquot from one box slot to another",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://box/<id>",
			ParamsHint:  "from_slot, to_box_id, to_slot, item_id",
		},
		{
			Action:      "pantry.remove_slot",
			Domain:      "pantry",
			Description: "Remove an item assignment from one or more box slots",
			WriteTier:   WriteTierApproval,
			TargetHint:  "pantry://box/<id>/slots/<A1..A6>",
			ParamsHint:  "slots, item_id",
		},
		{
			Action:      "pantry.export",
			Domain:      "pantry",
			Description: "Export pantry inventory to CSV/TSV/Markdown",
			WriteTier:   WriteTierAuto,
			TargetHint:  "pantry://items or pantry://selection",
			ParamsHint:  "format (csv|tsv|md), output_path",
		},

		// --- calendar (4 actions) ---
		{
			Action:      "calendar.create_event",
			Domain:      "calendar",
			Description: "Schedule a new experiment or lab calendar event on a date; when experiment_ref is given, appends a paired <step> into that existing .md doc (0 stray files)",
			WriteTier:   WriteTierApproval,
			TargetHint:  "calendar://events or calendar://date/<YYYY-MM-DD>",
			ParamsHint:  "date, title, start_time, duration, mode (hands_on|wait), folder, domain, kind, experiment_ref, notes",
		},
		{
			Action:      "calendar.reschedule",
			Domain:      "calendar",
			Description: "Reschedule an experiment or event to a new date",
			WriteTier:   WriteTierApproval,
			TargetHint:  "calendar://event/<id> or vault://<relpath>",
			ParamsHint:  "new_date, delta_days",
		},
		{
			Action:      "calendar.cascade_shift",
			Domain:      "calendar",
			Description: "Cascade-shift a multi-day experiment timeline and dependent events",
			WriteTier:   WriteTierApproval,
			TargetHint:  "calendar://event/<id> or vault://<relpath>",
			ParamsHint:  "delta_days, from_date, include_vivarium",
		},
		{
			Action:      "calendar.toggle_done",
			Domain:      "calendar",
			Description: "Toggle completion state of a scheduled calendar event",
			WriteTier:   WriteTierAuto,
			TargetHint:  "calendar://event/<id>",
			ParamsHint:  "done",
		},

		// --- gallery (5 actions) ---
		{
			Action:      "gallery.import",
			Domain:      "gallery",
			Description: "Import an existing image file from the vault into the lab gallery with optional metadata",
			WriteTier:   WriteTierAuto,
			TargetHint:  "gallery://photos",
			ParamsHint:  "path (or rel_path inside vault), caption?, tags?, experiment_id?, group?, timepoint?",
		},
		{
			Action:      "gallery.update",
			Domain:      "gallery",
			Description: "Update photo sidecar metadata (caption, tags, bucket, group, ref_doc, experiment/step/timepoint, pick_status)",
			WriteTier:   WriteTierApproval,
			TargetHint:  "gallery://photo/<id>",
			ParamsHint:  "caption, tags, add_tags, remove_tags, bucket, group (or sample_key), ref_doc, experiment_id, step_id, timepoint, pick_status, notes",
		},
		{
			Action:      "gallery.batch_update",
			Domain:      "gallery",
			Description: "Batch update metadata/tags across multiple gallery photos",
			WriteTier:   WriteTierApproval,
			TargetHint:  "gallery://photos/<id1,id2> or gallery://selection",
			ParamsHint:  "add_tags, remove_tags, group, ref_doc, caption_prefix",
		},
		{
			Action:      "gallery.pick_best",
			Domain:      "gallery",
			Description: "Pick the representative best image within a capture stack",
			WriteTier:   WriteTierApproval,
			TargetHint:  "gallery://photo/<id>",
			ParamsHint:  "stack_id",
		},
		{
			Action:      "gallery.insert_to_doc",
			Domain:      "gallery",
			Description: "Insert a gallery image as a figure reference into the active .md notebook",
			WriteTier:   WriteTierApproval,
			TargetHint:  "gallery://photo/<id>",
			ParamsHint:  "step_id, caption, doc_uri",
		},

		// --- krt (4 actions) ---
		{
			Action:      "krt.upsert_row",
			Domain:      "krt",
			Description: "Create or update a Key Resources Table (STAR Methods / RRID) row",
			WriteTier:   WriteTierApproval,
			TargetHint:  "krt://rows or krt://row/<id>",
			ParamsHint:  "category, resource_name, source, identifier, rrid, catalog_no, lot_no",
		},
		{
			Action:      "krt.delete_row",
			Domain:      "krt",
			Description: "Delete a row from the Key Resources Table",
			WriteTier:   WriteTierApproval,
			TargetHint:  "krt://row/<id>",
			ParamsHint:  "row_id (or pantry_id), reason",
		},
		{
			Action:      "krt.sync_pantry",
			Domain:      "krt",
			Description: "Sync verified KRT identifiers/catalog/lot fields back to pantry inventory",
			WriteTier:   WriteTierApproval,
			TargetHint:  "krt://rows",
			ParamsHint:  "row_ids (optional [string] subset), dry_run (bool)",
		},
		{
			Action:      "krt.export",
			Domain:      "krt",
			Description: "Export Key Resources Table to Markdown, CSV, or DOCX",
			WriteTier:   WriteTierAuto,
			TargetHint:  "krt://rows",
			ParamsHint:  "format (md|csv|docx), output_path",
		},

		// --- timer (5 actions) ---
		{
			Action:      "timer.start",
			Domain:      "timer",
			Description: "Start a benchtop or segmented step countdown timer (separating hands_on vs incubation)",
			WriteTier:   WriteTierAuto,
			TargetHint:  "timer://timer/<id> or timer://bench",
			ParamsHint:  "label, duration_sec, minutes, steps ([{title, minutes, duration_sec, kind: \"hands_on\"|\"incubation\", temp}])",
		},
		{
			Action:      "timer.pause",
			Domain:      "timer",
			Description: "Pause a running benchtop or step timer",
			WriteTier:   WriteTierAuto,
			TargetHint:  "timer://timer/<id> or timer://active",
			ParamsHint:  "",
		},
		{
			Action:      "timer.resume",
			Domain:      "timer",
			Description: "Resume a paused benchtop or step timer",
			WriteTier:   WriteTierAuto,
			TargetHint:  "timer://timer/<id> or timer://active",
			ParamsHint:  "",
		},
		{
			Action:      "timer.reset",
			Domain:      "timer",
			Description: "Reset a timer back to its configured duration",
			WriteTier:   WriteTierAuto,
			TargetHint:  "timer://timer/<id> or timer://bench",
			ParamsHint:  "",
		},
		{
			Action:      "timer.set",
			Domain:      "timer",
			Description: "Configure or create a benchtop timer duration and label",
			WriteTier:   WriteTierAuto,
			TargetHint:  "timer://timer/<id> or timer://bench",
			ParamsHint:  "label, duration_sec, minutes, auto_start",
		},

		// --- run (4 actions) ---
		{
			Action:      "run.check",
			Domain:      "run",
			Description: "Check or uncheck a benchtop step or checklist item in Run mode",
			WriteTier:   WriteTierAuto,
			TargetHint:  "run://current or run://step/<id>",
			ParamsHint:  "module_id (or step_id), item_id (or item_index), done (or checked, bool), note",
		},
		{
			Action:      "run.actual",
			Domain:      "run",
			Description: "Record an actual measured parameter or deviation during benchtop execution",
			WriteTier:   WriteTierApproval,
			TargetHint:  "run://current or run://step/<id>",
			ParamsHint:  "module_id, key (or param), actual (or actual_value), unit, note",
		},
		{
			Action:      "run.exclude_wells",
			Domain:      "run",
			Description: "Exclude (or un-exclude) contaminated or outlier wells from a plate readout with audit reason",
			WriteTier:   WriteTierApproval,
			TargetHint:  "run://current",
			ParamsHint:  "plate_id (or module_id), wells ([string]), excluded (bool, default true), reason",
		},
		{
			Action:        "run.unblind",
			Domain:        "run",
			Description:   "Unblind coded treatment groups after data lock (irreversible audit action; ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "run://current",
			ParamsHint:    "reason, operator",
		},

		// --- vault (10 actions) ---
		{
			Action:      "vault.create",
			Domain:      "vault",
			Description: "Create a new .md experiment document/note in the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<relpath>",
			ParamsHint:  "title, template, content, date, start_time, duration",
		},
		{
			Action:      "vault.mkdir",
			Domain:      "vault",
			Description: "Create a new folder inside the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<folder_path>",
			ParamsHint:  "",
		},
		{
			Action:      "vault.rename",
			Domain:      "vault",
			Description: "Rename a file or folder inside the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<relpath>",
			ParamsHint:  "new_name",
		},
		{
			Action:      "vault.move",
			Domain:      "vault",
			Description: "Move a file or folder to another folder inside the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<relpath>",
			ParamsHint:  "dest_path",
		},
		{
			Action:      "vault.duplicate",
			Domain:      "vault",
			Description: "Duplicate an experiment document in the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<relpath>",
			ParamsHint:  "dest_path, new_title",
		},
		{
			Action:        "vault.delete",
			Domain:        "vault",
			Description:   "Move a vault file or folder to trash (destructive; ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "vault://<relpath>",
			ParamsHint:    "reason",
		},
		{
			Action:      "vault.restore_trash",
			Domain:      "vault",
			Description: "Restore a previously trashed file back into the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<trash_item>",
			ParamsHint:  "dest_path",
		},
		{
			Action:      "vault.save_template",
			Domain:      "vault",
			Description: "Save the current or target .md document as a reusable vault template",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://<relpath>",
			ParamsHint:  "template_name, category",
		},
		{
			Action:      "vault.import_asset",
			Domain:      "vault",
			Description: "Import an external local data/attachment file (CSV, TSV, XLSX, JSON, PDF, TXT, MD, PNG, etc.) into the vault's assets/ folder with SHA-256 deduplication and optional link to an experiment document",
			WriteTier:   WriteTierAuto,
			TargetHint:  "vault://assets",
			ParamsHint:  "path (local file path), name? (target filename), link_to? (experiment .md rel_path to append markdown link)",
		},
		{
			Action:      "vault.backup_zip",
			Domain:      "vault",
			Description: "Export a point-in-time ZIP backup archive of the vault",
			WriteTier:   WriteTierApproval,
			TargetHint:  "vault://files",
			ParamsHint:  "output_path, include_media",
		},
		{
			Action:        "vault.seal",
			Domain:        "vault",
			Description:   "Cryptographically seal/sign an experiment record against further edits (irreversible; ALWAYS requires explicit approval)",
			WriteTier:     WriteTierApproval,
			ForceApproval: true,
			TargetHint:    "vault://<relpath>",
			ParamsHint:    "signer, statement",
		},

		// --- ui (9 actions) ---
		{
			Action:      "ui.open",
			Domain:      "ui",
			Description: "Open a workbench view, panel, document, or deep-link URI in the desktop UI",
			WriteTier:   WriteTierAuto,
			TargetHint:  "vault://<relpath>#L<n>, vivarium://cage/<id>, pantry://item/<id>, calendar://date/<ymd>, gallery://photo/<id>, or krt://rows",
			ParamsHint:  "tab, subtab, anchor",
		},
		{
			Action:      "ui.select",
			Domain:      "ui",
			Description: "Update the live GUI selection in vivarium, pantry, or gallery",
			WriteTier:   WriteTierAuto,
			TargetHint:  "vivarium://cages/<id1,id2>, pantry://items/<id1,id2>, or gallery://photos/<id1,id2>",
			ParamsHint:  "ids, mode (replace|add|clear)",
		},
		{
			Action:      "ui.prefill_new",
			Domain:      "ui",
			Description: "Open and prefill a creation dialog for human review without saving yet",
			WriteTier:   WriteTierAuto,
			TargetHint:  "pantry://items, vivarium://cages, calendar://events, or vault://files",
			ParamsHint:  "fields (object of prefilled form values)",
		},
		{
			Action:      "ui.set_mode",
			Domain:      "ui",
			Description: "Switch the active experiment view between design and run modes",
			WriteTier:   WriteTierAuto,
			TargetHint:  "ui://state",
			ParamsHint:  "mode (design|run)",
		},
		{
			Action:      "ui.undo",
			Domain:      "ui",
			Description: "Undo the most recent UI editor action",
			WriteTier:   WriteTierAuto,
			TargetHint:  "ui://state",
			ParamsHint:  "steps",
		},
		{
			Action:      "ui.redo",
			Domain:      "ui",
			Description: "Redo the most recently undone UI editor action",
			WriteTier:   WriteTierAuto,
			TargetHint:  "ui://state",
			ParamsHint:  "steps",
		},
		{
			Action:      "ui.export",
			Domain:      "ui",
			Description: "Export the active experiment notebook (PDF/HTML/Markdown/DOCX)",
			WriteTier:   WriteTierAuto,
			TargetHint:  "vault://<relpath>",
			ParamsHint:  "format (pdf|html|md|docx), output_path",
		},
		{
			Action:      "ui.sync_lan",
			Domain:      "ui",
			Description: "Trigger LAN peer synchronization across lab devices",
			WriteTier:   WriteTierApproval,
			TargetHint:  "ui://state",
			ParamsHint:  "peer_id",
		},
		{
			Action:      "ui.pin",
			Domain:      "ui",
			Description: "Pin or unpin a file, reagent, or cage in the workspace sidebar",
			WriteTier:   WriteTierAuto,
			TargetHint:  "vault://<relpath>, pantry://item/<id>, or vivarium://cage/<id>",
			ParamsHint:  "pinned (bool)",
		},

		// --- cfg (1 action) ---
		{
			Action:      "cfg.set",
			Domain:      "cfg",
			Description: "Update an allowlisted non-secret AsterLab configuration setting",
			WriteTier:   WriteTierApproval,
			TargetHint:  "cfg://settings or cfg://key/<name>",
			ParamsHint:  "key, value (secret keys/API tokens are always rejected)",
		},
		// --- mermaid (2 in-process actions; XC-2026-007 non-quantitative) ---
		{
			Action:      "mermaid.validate",
			Domain:      "mermaid",
			Description: "In-process 30us syntax/layout check for all 22+ Mermaid diagram kinds (flowchart, sequenceDiagram, stateDiagram-v2, gantt, pie, mindmap, classDiagram, erDiagram, timeline, xychart-beta, quadrantChart, gitGraph, sankey-beta, radar-beta, treemap-beta, journey, kanban, block-beta, architecture-beta, packet-beta, C4*, requirementDiagram). XC-2026-007: use Mermaid for static/conceptual diagrams & CONSORT flows; use workflow_dag/qc_gate for executable steps/QC blocking; never disguise Mermaid as quantitative statistics.",
			WriteTier:   WriteTierAuto,
			ParamsHint:  "source (required), container_width (e.g. 360 drawer / 402 mobile), auto_direction (bool), direction_breakpoint (default 540), max_nodes (<=400), max_edges (<=1200), include_svg (bool)",
		},
		{
			Action:      "mermaid.render",
			Domain:      "mermaid",
			Description: "Compile, validate, and render a sanitized XSS-free pure-vector SVG from Mermaid source; optionally export .svg into vault assets/. XC-2026-007: non-quantitative illustration only (never cite Mermaid text/charts as measured quantitative results).",
			WriteTier:   WriteTierAuto,
			TargetHint:  "optional vault://assets/<name>.svg",
			ParamsHint:  "source (required), theme (light|warm|dark|oled), container_width, auto_direction, direction_breakpoint, show_dot_grid (bool), include_background (bool), export_path (relative .svg; bare filename -> assets/)",
		},
	}

	reg := &ActionRegistry{
		ordered:  specs,
		byAction: make(map[string]ActionSpec, len(specs)),
		byDomain: make(map[string][]ActionSpec),
	}
	seenDomain := map[string]bool{}
	for _, sp := range specs {
		reg.byAction[sp.Action] = sp
		reg.byDomain[sp.Domain] = append(reg.byDomain[sp.Domain], sp)
		if !seenDomain[sp.Domain] {
			seenDomain[sp.Domain] = true
			reg.domains = append(reg.domains, sp.Domain)
		}
	}
	return reg
}

// Lookup finds an ActionSpec by normalized `<domain>.<verb>` name.
func (r *ActionRegistry) Lookup(action string) (ActionSpec, bool) {
	if r == nil {
		return ActionSpec{}, false
	}
	sp, ok := r.byAction[strings.ToLower(strings.TrimSpace(action))]
	return sp, ok
}

// List returns all registered ActionSpecs in canonical order.
func (r *ActionRegistry) List() []ActionSpec {
	if r == nil {
		return nil
	}
	out := make([]ActionSpec, len(r.ordered))
	copy(out, r.ordered)
	return out
}

// Domains returns all registered action domains in canonical order.
func (r *ActionRegistry) Domains() []string {
	if r == nil {
		return nil
	}
	out := make([]string, len(r.domains))
	copy(out, r.domains)
	return out
}

// ByDomain returns all ActionSpecs belonging to domain.
func (r *ActionRegistry) ByDomain(domain string) []ActionSpec {
	if r == nil {
		return nil
	}
	list := r.byDomain[strings.ToLower(strings.TrimSpace(domain))]
	out := make([]ActionSpec, len(list))
	copy(out, list)
	return out
}

// HelpJSON renders a compact progressive-disclosure JSON catalog for
// `read("help://actions")` (when domain == "") or `read("help://actions/<domain>")`.
func (r *ActionRegistry) HelpJSON(domain string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	if d == "" || d == "all" || d == "index" {
		type domainSummary struct {
			Domain  string   `json:"domain"`
			Count   int      `json:"count"`
			Actions []string `json:"actions"`
		}
		summaries := make([]domainSummary, 0, len(r.domains))
		for _, dom := range r.domains {
			specs := r.byDomain[dom]
			names := make([]string, 0, len(specs))
			for _, sp := range specs {
				names = append(names, sp.Action)
			}
			summaries = append(summaries, domainSummary{
				Domain:  dom,
				Count:   len(specs),
				Actions: names,
			})
		}
		return marshalHelpJSON(map[string]any{
			"uri":           "help://actions",
			"total_actions": len(r.ordered),
			"hint":          `call read("help://actions/<domain>") for target_hint, params_hint, and write_tier`,
			"domains":       summaries,
		})
	}

	specs := r.ByDomain(d)
	if len(specs) == 0 {
		return "", codedErr(
			"UNKNOWN_DOMAIN",
			fmt.Sprintf("unknown action domain %q", domain),
			fmt.Sprintf("available domains: %s (call read(\"help://actions\") for overview)", strings.Join(r.Domains(), ", ")),
		)
	}
	return marshalHelpJSON(map[string]any{
		"uri":     "help://actions/" + d,
		"domain":  d,
		"count":   len(specs),
		"actions": specs,
	})
}

func (r *ActionRegistry) unknownActionError(rawAction string) error {
	norm := strings.ToLower(strings.TrimSpace(rawAction))
	if dot := strings.IndexByte(norm, '.'); dot > 0 {
		dom := norm[:dot]
		if specs := r.ByDomain(dom); len(specs) > 0 {
			names := make([]string, 0, len(specs))
			for _, sp := range specs {
				names = append(names, sp.Action)
			}
			return codedErr(
				"UNKNOWN_ACTION",
				fmt.Sprintf("unknown action %q in domain %q", rawAction, dom),
				fmt.Sprintf("valid %s actions: %s | call read(\"help://actions/%s\") for full parameter hints", dom, strings.Join(names, ", "), dom),
			)
		}
	}
	// Try prefix/substring suggestions across all domains.
	var matches []string
	if norm != "" {
		for _, sp := range r.ordered {
			if strings.Contains(sp.Action, norm) || strings.Contains(sp.Domain, norm) {
				matches = append(matches, sp.Action)
			}
		}
		sort.Strings(matches)
		if len(matches) > 8 {
			matches = matches[:8]
		}
	}
	hint := fmt.Sprintf("use <domain>.<verb> across domains [%s] and call read(\"help://actions\") to inspect actions", strings.Join(r.Domains(), ", "))
	if len(matches) > 0 {
		hint = fmt.Sprintf("did you mean one of: %s? | %s", strings.Join(matches, ", "), hint)
	}
	return codedErr("UNKNOWN_ACTION", fmt.Sprintf("unknown action %q", rawAction), hint)
}

func renderHelpActionsURI(uri string) (string, error) {
	trimmed := strings.TrimSpace(uri)
	rest := strings.Trim(strings.TrimPrefix(trimmed, "help://"), "/")
	if rest == "" || rest == "actions" {
		return DefaultActionRegistry().HelpJSON("")
	}
	if strings.HasPrefix(rest, "actions/") {
		dom := strings.Trim(strings.TrimPrefix(rest, "actions/"), "/")
		return DefaultActionRegistry().HelpJSON(dom)
	}
	return "", codedErr("INVALID_URI", fmt.Sprintf("unsupported help URI %q", uri), `use read("help://actions") or read("help://actions/<domain>")`)
}

func actToolInfo() *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: "act",
		Desc: `Execute a domain-scoped application control action across AsterLab (vivarium.*, pantry.*, calendar.*, gallery.*, krt.*, timer.*, run.*, vault.*, ui.*, cfg.*, mermaid.*). Call read("help://actions") or read("help://actions/<domain>") for exact actions, targets, and params. mermaid.validate / mermaid.render run in-process for all 22+ Mermaid kinds (XC-2026-007: static/conceptual diagrams & CONSORT flows only; use workflow_dag/qc_gate for executable steps/QC gates; never disguise Mermaid as quantitative stats). Daily workspace actions execute directly under default ApprovalAutoEdit; irreversible/destructive actions (vault.seal, run.unblind, vault.delete, pantry.delete, pantry.box_delete, vivarium.delete, vivarium.attrition) ALWAYS require explicit approval.`,
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"action": {Type: schema.String, Required: true, Desc: "Namespaced action verb <domain>.<verb>, e.g. vivarium.weigh, pantry.dispense, calendar.reschedule, timer.start, ui.open, mermaid.validate, mermaid.render"},
			"target": {Type: schema.String, Desc: "Optional workspace URI target (e.g. vivarium://cage/C-104, pantry://item/PN-012, pantry://box/B-01/slots/A1..A6, vault://exp.md, vault://assets/diagram.svg)"},
			"params": {Type: schema.Object, Desc: "Optional domain-specific parameters object for the action"},
		}),
	}
}

type actToolArgs struct {
	Action string         `json:"action"`
	Target string         `json:"target"`
	Params map[string]any `json:"params,omitempty"`
}

// buildActTool constructs the 6th unified primitive `act(action, target, params)`
// backed by host.WorkspaceActionHost and governed by DefaultActionRegistry().
func buildActTool(ws host.WorkspaceHost) LoopTool {
	return buildActToolWithVault(ws, "")
}

// buildActToolWithVault constructs `act(action, target, params)` with an optional
// vaultRoot so in-process `mermaid.render` can export sanitized SVG files into
// `<vaultRoot>/assets/` even when no WorkspaceActionHost is attached.
func buildActToolWithVault(ws host.WorkspaceHost, vaultRoot string) LoopTool {
	reg := DefaultActionRegistry()
	return LoopTool{
		Name:       "act",
		Info:       actToolInfo(),
		ReadOnly:   false,
		MutatesDoc: false,
		PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
			var req actToolArgs
			if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
				return nil, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `resend act args as {"action":"<domain>.<verb>","target":"...","params":{...}}`)
			}
			actionName := strings.ToLower(strings.TrimSpace(req.Action))
			if actionName == "" {
				return nil, codedErr("INVALID_ARGS", "action is required", `set action to <domain>.<verb> or call read("help://actions")`)
			}
			spec, ok := reg.Lookup(actionName)
			if !ok {
				return nil, reg.unknownActionError(req.Action)
			}

			target := strings.TrimSpace(req.Target)
			if target != "" {
				if _, err := host.ParseWorkspaceURI(target); err != nil {
					hint := "provide a valid workspace URI such as vivarium://cage/C-104 or pantry://item/PN-012"
					if spec.TargetHint != "" {
						hint = "expected target format: " + spec.TargetHint
					}
					return nil, codedErr("INVALID_URI", err.Error(), hint)
				}
			}

			if spec.Domain == "mermaid" {
				outJSON, merr := runMermaidAct(spec, target, req.Params, vaultRoot)
				if merr != nil {
					return nil, merr
				}
				effectiveURI := target
				if effectiveURI == "" {
					effectiveURI = "act://" + spec.Action
				}
				return &PendingWrite{
					ToolName:      "act",
					CallID:        callID,
					ArgsJSON:      argsJSON,
					URI:           effectiveURI,
					BlockedOutput: outJSON,
				}, nil
			}

			if spec.Action == "cfg.set" {
				if badKey := detectSecretCfgKey(target, req.Params); badKey != "" {
					return nil, codedErr("SECURITY_BLOCKED", fmt.Sprintf("writing secret configuration key %q via cfg.set is prohibited", badKey), "manage API keys, tokens, and credentials only in the secure system keychain")
				}
			}

			if ws == nil {
				return nil, codedErr("ACTION_HOST_UNAVAILABLE", "workspace host is not attached", "attach a host implementing host.WorkspaceActionHost")
			}
			actionHost, ok := ws.(host.WorkspaceActionHost)
			if !ok {
				return nil, codedErr("ACTION_HOST_UNAVAILABLE", "attached workspace host does not implement WorkspaceActionHost", "wire host.WorkspaceActionHost on the active AsterLab host")
			}

			actionReq := host.ActionRequest{
				Action: spec.Action,
				Target: target,
				Params: req.Params,
			}
			prepared, err := actionHost.PrepareWorkspaceAction(ctx, actionReq)
			if err != nil {
				return nil, err
			}
			if prepared == nil {
				prepared = &host.WorkspaceEditPrepared{
					Action: spec.Action,
					Target: target,
				}
			}
			if prepared.Action == "" {
				prepared.Action = spec.Action
			}
			if prepared.Target == "" {
				prepared.Target = target
			}

			effectiveURI := target
			if effectiveURI == "" {
				effectiveURI = "act://" + spec.Action
			}
			diffPreview := strings.TrimSpace(prepared.DiffPreview)
			if diffPreview == "" {
				diffPreview = strings.TrimSpace(prepared.Summary)
			}
			if diffPreview == "" {
				diffPreview = fmt.Sprintf("%s %s", spec.Action, effectiveURI)
			}

			forceApproval := spec.ForceApproval || prepared.RequireApproval
			if !forceApproval && spec.WriteTier == WriteTierAuto {
				res, cerr := actionHost.CommitWorkspaceAction(ctx, prepared)
				if cerr != nil {
					return nil, cerr
				}
				outJSON, merr := marshalActResult(spec.Action, effectiveURI, res)
				if merr != nil {
					return nil, merr
				}
				return &PendingWrite{
					ToolName:      "act",
					CallID:        callID,
					ArgsJSON:      argsJSON,
					URI:           effectiveURI,
					BlockedOutput: outJSON,
				}, nil
			}

			return &PendingWrite{
				ToolName:       "act",
				CallID:         callID,
				ArgsJSON:       argsJSON,
				URI:            effectiveURI,
				DiffPreview:    diffPreview,
				PreparedAction: prepared,
				ForceApproval:  forceApproval,
			}, nil
		},
		CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
			if ws == nil {
				return "", codedErr("ACTION_HOST_UNAVAILABLE", "workspace host is not attached", "attach a host implementing host.WorkspaceActionHost")
			}
			actionHost, ok := ws.(host.WorkspaceActionHost)
			if !ok {
				return "", codedErr("ACTION_HOST_UNAVAILABLE", "attached workspace host does not implement WorkspaceActionHost", "wire host.WorkspaceActionHost on the active AsterLab host")
			}
			prepared := pw.PreparedAction
			if prepared == nil {
				var req actToolArgs
				if err := json.Unmarshal([]byte(pw.ArgsJSON), &req); err != nil {
					return "", codedErr("INVALID_ARGS", "malformed checkpoint args: "+err.Error(), "retry action")
				}
				var err error
				prepared, err = actionHost.PrepareWorkspaceAction(ctx, host.ActionRequest{
					Action: strings.ToLower(strings.TrimSpace(req.Action)),
					Target: strings.TrimSpace(req.Target),
					Params: req.Params,
				})
				if err != nil {
					return "", err
				}
			}
			res, err := actionHost.CommitWorkspaceAction(ctx, prepared)
			if err != nil {
				return "", err
			}
			actionName := ""
			if prepared != nil {
				actionName = prepared.Action
			}
			return marshalActResult(actionName, pw.URI, res)
		},
		DeclineWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			var probe struct {
				Action string `json:"action"`
			}
			if pw != nil {
				_ = json.Unmarshal([]byte(pw.ArgsJSON), &probe)
			}
			actName := strings.TrimSpace(probe.Action)
			if actName == "" {
				actName = "act"
			}
			b, _ := json.Marshal(map[string]any{
				"ok":     false,
				"status": "blocked",
				"action": actName,
				"error": map[string]any{
					"code":    "DECLINED_BY_USER",
					"message": "action declined by user",
					"hint":    "no changes committed",
				},
			})
			return string(b), nil
		},
	}
}

func marshalActResult(action, target string, res *host.WorkspaceEditResult) (string, error) {
	if res == nil {
		res = &host.WorkspaceEditResult{OK: true, Action: action, Target: target}
	}
	if res.Action == "" {
		res.Action = action
	}
	if res.Target == "" {
		res.Target = target
	}
	b, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func isSecretCfgKeyName(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return false
	}
	norm = strings.ReplaceAll(norm, "-", "_")
	for _, needle := range []string{
		"api_key", "apikey", "token", "secret", "password", "passwd",
		"credential", "private_key", "access_key", "bearer", "auth_key",
	} {
		if strings.Contains(norm, needle) {
			return true
		}
	}
	return false
}

func detectSecretCfgKey(target string, params map[string]any) string {
	if t := strings.TrimSpace(target); t != "" {
		rest := strings.Trim(strings.TrimPrefix(strings.ToLower(t), "cfg://"), "/")
		if isSecretCfgKeyName(rest) {
			return rest
		}
	}
	if len(params) == 0 {
		return ""
	}
	// Deterministic sorted scan over params keys.
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if isSecretCfgKeyName(k) {
			return k
		}
		if s, ok := params[k].(string); ok {
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "key" || lk == "name" || lk == "setting" || lk == "field" || lk == "path" {
				if isSecretCfgKeyName(s) {
					return s
				}
			}
		}
	}
	return ""
}
