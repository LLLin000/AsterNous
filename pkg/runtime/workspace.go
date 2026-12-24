package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

type InfoStateKind string

const (
	StateConfirmedFact     InfoStateKind = "ConfirmedFact"
	StateUserConstraint    InfoStateKind = "UserConstraint"
	StateCandidateOption   InfoStateKind = "CandidateOption"
	StateEvidenceRef       InfoStateKind = "EvidenceRef"
	StateAISuggestion      InfoStateKind = "AISuggestion"
	StateConfirmedDecision InfoStateKind = "ConfirmedDecision"
	StateOpenQuestion      InfoStateKind = "OpenQuestion"
	StateRejectedOption    InfoStateKind = "RejectedOption"
)

type WorkspaceEntry struct {
	ID            string        `json:"id"`
	Kind          InfoStateKind `json:"kind"`
	Summary       string        `json:"summary"`
	SourceURI     string        `json:"source_uri,omitempty"`
	LinkedBlockID string        `json:"linked_block_id,omitempty"`
	Resolved      bool          `json:"resolved,omitempty"`
	UpdatedAt     string        `json:"updated_at"`
}

// WorkspaceLedger persists the 8 scientific design states per document under
// .asterlab/workspaces/<doc_id>.json without polluting .asterml.
type WorkspaceLedger struct {
	DocID   string           `json:"doc_id"`
	Goal    string           `json:"goal"`
	Entries []WorkspaceEntry `json:"entries"`
	path    string
}

func OpenWorkspaceLedger(vaultRoot, docID, goal string) (*WorkspaceLedger, error) {
	path := filepath.Join(vaultRoot, ".asterlab", "workspaces", docID+".json")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &WorkspaceLedger{DocID: docID, Goal: goal, path: path}, nil
	}
	if err != nil {
		return nil, err
	}
	var wl WorkspaceLedger
	if err := json.Unmarshal(b, &wl); err != nil {
		return nil, err
	}
	wl.path = path
	if goal != "" && wl.Goal == "" {
		wl.Goal = goal
	}
	return &wl, nil
}

func (wl *WorkspaceLedger) Upsert(entry WorkspaceEntry) error {
	if wl == nil {
		return fmt.Errorf("workspace ledger is nil")
	}
	entry.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	replaced := false
	for i := range wl.Entries {
		if wl.Entries[i].ID == entry.ID {
			wl.Entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		wl.Entries = append(wl.Entries, entry)
	}
	return wl.save()
}

func (wl *WorkspaceLedger) Remove(id string) error {
	if wl == nil {
		return fmt.Errorf("workspace ledger is nil")
	}
	if id == "" {
		return fmt.Errorf("entry id is required")
	}
	next := make([]WorkspaceEntry, 0, len(wl.Entries))
	removed := false
	for _, e := range wl.Entries {
		if e.ID == id {
			removed = true
			continue
		}
		next = append(next, e)
	}
	if !removed {
		return nil
	}
	wl.Entries = next
	return wl.save()
}

func (wl *WorkspaceLedger) Filter(kind InfoStateKind) []WorkspaceEntry {
	if wl == nil {
		return nil
	}
	var out []WorkspaceEntry
	for _, e := range wl.Entries {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (wl *WorkspaceLedger) SnapshotJSON() ([]byte, error) {
	if wl == nil {
		return []byte("{}"), nil
	}
	return json.MarshalIndent(wl, "", "  ")
}

func (wl *WorkspaceLedger) save() error {
	if wl.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(wl.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(wl, "", "  ")
	if err != nil {
		return err
	}
	tmp := wl.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, wl.path)
}

// BuildStaticPrefix constructs the byte-immutable cold system prefix for
// KV-cache stability. Unified 5-primitive guidance is now the sole prefix path.
func BuildStaticPrefix(skillIndex string) string {
	return BuildStaticPrefixWithACI(skillIndex)
}

// BuildStaticPrefixWithACI constructs the byte-immutable cold prefix for the
// converged 5-primitive orthogonal scientific tool surface so KV-cache
// stability and tool descriptions never diverge across arms or models.
func BuildStaticPrefixWithACI(skillIndex string) string {
	var b strings.Builder
	b.WriteString("## L0 · AsterNous Scientific Harness Rules\n")
	b.WriteString("Use the 5 orthogonal scientific primitives:\n")
	b.WriteString("- read: unified URI read & discovery (asterml://current/{raw|objects|graph|schedule|assess|outline}, obj://<id>, scene://<id>, ledger://{current|open_questions|decisions|evidence|constraints|facts}, capability://search?q=..., agent://<id>, skill://{index|<name>}, source://search/{web|lit}?q=..., doi://, pmid://, pmc://, vault://, cmd://list, calendar://, pantry://, vivarium://, reagent://, timer://active, mcp://, rrid://, pubchem://, https://)\n")
	b.WriteString("- edit: atomic document & ledger mutation via HarnessGate + Intent WAL (action='insert' | 'update' | 'ops' | 'ledger', auto-returns SciGraph diagnostics)\n")
	b.WriteString("- compute: unified typed scientific computation & plate layout dispatched by action:\n")
	b.WriteString("  * create_plate (SC-01/07): title, format, topology, direction, edge_blank, groups (commits via approval gate)\n")
	b.WriteString("  * assign_samples (SC-01/07): plate_id, group_id/group_name, wells, role, samples, replicates, pinned_wells (commits via approval gate)\n")
	b.WriteString("  * prepare_solution (SC-11, Draft-first): mode (ratio_dilution|c1v1|mass_conc|molarity), ratio_denom, volume_per_target_ul, target_count, overage_pct, plate_id, target_scope, stock_conc/unit, target_conc/unit, final_volume/unit, mw, commit\n")
	b.WriteString("  * serial_dilution (SC-13, Draft-first): top_concentration, concentration_unit, dilution_factor, steps, volume_per_well_ul, replicates_per_concentration, dead_volume_per_step_ul, include_zero, mode, commit\n")
	b.WriteString("  * calculate_seeding (SC-14, Draft-first): target_well_count/plate_id, target_cells_per_well, volume_per_well_ul, overage_pct, actual_stock_cells_per_ml, square_counts, dead_counts, dilution_factor, commit\n")
	b.WriteString("  * fit_standard_curve (SC-25, Draft-first): model (ols|wls_1_x|wls_1_x2|4pl), conc_unit, standards, unknowns, commit\n")
	b.WriteString("  * analyze_readout (SC-24/26/28, read-only): kind (cck8|dose_response|qpcr|plate_heatmap), data_table_id/cells/dose_points, control_group, blank_mode, sample_linkage, target_gene, reference_gene\n")
	b.WriteString("- viz: declarative interactive scene IR (catalog, schema, compose, patch, compile_to, get, patch_ir)\n")
	b.WriteString("- delegate: isolated read-only subagent reusing the loop and persisting structured JSON at agent://<id>\n")
	b.WriteString("Scientific Safety Rules:\n")
	b.WriteString("1. Never fabricate numbers, citations, DOIs, RRIDs, or missing measurements (e.g. cell count); compute(action='calculate_seeding') returns draft_waiting_input when stock density is unknown.\n")
	b.WriteString("2. Never clamp negative diluent volumes or out-of-range standard curve unknowns; report blocked/out-of-range diagnostics explicitly.\n")
	b.WriteString("3. Never coerce missing, invalid, undetected, or excluded wells to 0.\n")
	b.WriteString("4. Respect LOCKED_RECORDED_DATA, PINNED_WELLS_LOCKED, AMBIGUOUS_OBJECT (ask/list candidates instead of guessing), and ModeLab blocks.\n")
	if strings.TrimSpace(skillIndex) != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(skillIndex))
		b.WriteByte('\n')
	}
	return b.String()
}

// BuildTailReminder constructs the hot tail <system-reminder> appended to the
// latest user turn so KV-cache prefixes remain intact while keeping L1 invariants
// and L2 LiveDocument status salient.
func BuildTailReminder(wl *WorkspaceLedger, doc *tx.LiveDocument, focusStep string) (string, tx.ContextNotice, error) {
	var notice tx.ContextNotice
	if doc != nil {
		var err error
		notice, err = doc.RefreshContext()
		if err != nil {
			return "", notice, err
		}
	}

	var b strings.Builder
	b.WriteString("<system-reminder>\n")
	if wl != nil {
		b.WriteString(fmt.Sprintf("## L1 · Scientific Design Workspace (%s)\n", wl.DocID))
		if wl.Goal != "" {
			b.WriteString(fmt.Sprintf("- Goal: %s\n", wl.Goal))
		}
		for _, e := range wl.Entries {
			if e.Resolved {
				continue
			}
			switch e.Kind {
			case StateConfirmedFact, StateUserConstraint, StateEvidenceRef, StateCandidateOption, StateConfirmedDecision, StateOpenQuestion, StateRejectedOption:
				b.WriteString(fmt.Sprintf("- [%s] (%s) %s", e.Kind, e.ID, e.Summary))
				if e.SourceURI != "" {
					b.WriteString(fmt.Sprintf(" (%s)", e.SourceURI))
				}
				if e.LinkedBlockID != "" {
					b.WriteString(fmt.Sprintf(" [block:%s]", e.LinkedBlockID))
				}
				b.WriteByte('\n')
			}
		}
	}
	if doc != nil {
		b.WriteString("## L2 · LiveDocument State\n")
		b.WriteString(fmt.Sprintf("- Path: %s\n- DiskHash: %s\n- Dirty: %v\n", doc.Path, doc.DiskHash, doc.Dirty))
		if notice.Message != "" {
			b.WriteString(fmt.Sprintf("- Notice: %s\n", notice.Message))
		}
	}
	if focusStep != "" {
		b.WriteString("## L3 · Focus\n")
		b.WriteString(focusStep + "\n")
	}
	b.WriteString("</system-reminder>")
	return b.String(), notice, nil
}

// AssembleContext combines the cold prefix and hot tail reminder for callers
// inspecting the full effective context.
func AssembleContext(wl *WorkspaceLedger, doc *tx.LiveDocument, focusStep string) (string, tx.ContextNotice, error) {
	tail, notice, err := BuildTailReminder(wl, doc, focusStep)
	if err != nil {
		return "", notice, err
	}
	return BuildStaticPrefix("") + "\n" + tail, notice, nil
}
