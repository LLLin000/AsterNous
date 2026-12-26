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
// converged 6 minimal scientific primitives (Read / Edit / Act / Eval /
// Delegate / AskUser) so KV-cache stability and tool descriptions stay lean.
func BuildStaticPrefixWithACI(skillIndex string) string {
	var b strings.Builder
	b.WriteString("## L0 · AsterNous Scientific Harness Rules\n")
	b.WriteString("AsterLab is a semantically connected scientific notebook. Use the 6 minimal primitives:\n")
	b.WriteString("- read(uri): pure-URL read & discovery across asterml://current/{raw|objects|graph|schedule|assess|outline}, obj://<id>, ledger://{current|open_questions|decisions|evidence|constraints|facts}, vault://{relpath|index}, vivarium://, pantry://, calendar://, timer://, run://, labguide://, gallery://, krt://, ui://, app://, cfg://, help://actions[/<domain>], reagent://, skill://{index|<name>}, agent://<id>, cmd://list, scheme://index, source://search/{web|lit}?q=..., doi://, pmid://, pmc://, rrid://, pubchem://, mcp://, https://\n")
	b.WriteString("- edit(uri, ...): atomic .asterml notebook & ledger:// edits via HarnessGate + Intent WAL (auto-returns SciGraph diagnostics)\n")
	b.WriteString("- act(action, target, params): domain-scoped app & workspace control across vivarium.*, pantry.*, calendar.*, gallery.*, krt.*, timer.*, run.*, vault.*, ui.*, cfg.* (call read(\"help://actions/<domain>\") for exact verbs, targets, and params)\n")
	b.WriteString("- eval(code, runtime): execute calculations, unit conversions, plate math, CSV/readout analysis, or figure plotting (desktop: native Python/R/Shell under ApprovalMode with automatic pure-Go JS fallback; mobile: pure-Go ES6 JS)\n")
	b.WriteString("- delegate(task): isolated read-only subagent reusing the loop and persisting structured JSON at agent://<id>\n")
	b.WriteString("- ask_user(question, options): ask concise structured clarifying questions or confirmations when ambiguity blocks proceeding safely\n")
	b.WriteString("Native Rich Output (zero custom JSON UI DSL):\n")
	b.WriteString("- Emit standard ```asterlab fenced YAML blocks when proposing plates, reagent preps, serial dilutions, gels, PCR, or schedules so the researcher can preview them natively and insert into their notebook with one click.\n")
	b.WriteString("- Emit ```svg fences for custom schematics/diagrams, LaTeX ($...$/$$...$$) for equations, ```diff for revisions, and ```csv/```tsv for tabular previews.\n")
	b.WriteString("Scientific Safety Rules:\n")
	b.WriteString("1. Never fabricate numbers, citations, DOIs, RRIDs, or missing measurements (e.g. cell count); use ask_user when a required measurement is missing.\n")
	b.WriteString("2. Never clamp negative diluent volumes or out-of-range standard curve unknowns; report blocked/out-of-range diagnostics explicitly.\n")
	b.WriteString("3. Never coerce missing, invalid, undetected, or excluded wells to 0, and never mix edge_pbs moat wells into absorbance blanks or confuse technical repeats with biological n.\n")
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
