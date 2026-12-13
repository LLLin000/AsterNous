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
	ID        string        `json:"id"`
	Kind      InfoStateKind `json:"kind"`
	Summary   string        `json:"summary"`
	SourceURI string        `json:"source_uri,omitempty"`
	UpdatedAt string        `json:"updated_at"`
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
// KV-cache stability: L0 rules + Level 1 Skill index only (no timestamps,
// hashes, dirty flags, or mutable workspace entries).
func BuildStaticPrefix(skillIndex string) string {
	var b strings.Builder
	b.WriteString("## L0 · AsterNous Scientific Harness Rules\n")
	b.WriteString("Use the 4 orthogonal primitives (read, edit, calc, viz).\n")
	b.WriteString("Never fabricate numbers, citations, DOIs, or RRIDs. Never do unit conversions mentally; use calc.\n")
	b.WriteString("Read built-in workspace state via read (calendar://, pantry://, vivarium://, timer://, vault://index, cmd://list, cmd://describe/<id>); execute structured document commands in-process via edit command_id ops (never shell/CLI).\n")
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
			switch e.Kind {
			case StateUserConstraint, StateConfirmedDecision, StateOpenQuestion, StateRejectedOption, StateConfirmedFact:
				b.WriteString(fmt.Sprintf("- [%s] %s", e.Kind, e.Summary))
				if e.SourceURI != "" {
					b.WriteString(fmt.Sprintf(" (%s)", e.SourceURI))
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
