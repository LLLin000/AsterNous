package astercore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestCmdDiscoveryAndInProcessBatchCommit(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	initial := "# IF Experiment\n\nInitial protocol note.\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(dir, func(string) bool { return true })
	h := NewHost(doc, gate)

	if h.Workspace == nil {
		t.Fatal("expected non-nil Host.Workspace")
	}

	// 1. cmd://list
	listJSON, err := h.Workspace.ReadWorkspace("cmd://list", "", 0, 0)
	if err != nil {
		t.Fatalf("cmd://list: %v", err)
	}
	var listResp struct {
		Count    int `json:"count"`
		Commands []struct {
			ID string `json:"id"`
		} `json:"commands"`
	}
	if err := json.Unmarshal([]byte(listJSON), &listResp); err != nil {
		t.Fatalf("unmarshal cmd://list: %v", err)
	}
	if listResp.Count < 10 {
		t.Fatalf("expected >=10 astercmd commands, got %d", listResp.Count)
	}

	// 2. cmd://describe/plate.assign_wells
	descJSON, err := h.Workspace.ReadWorkspace("cmd://describe/plate.assign_wells", "", 0, 0)
	if err != nil {
		t.Fatalf("cmd://describe: %v", err)
	}
	if !strings.Contains(descJSON, "plate_id") || !strings.Contains(descJSON, "group_id") {
		t.Fatalf("expected plate.assign_wells schema in %s", descJSON)
	}

	// 3. In-process astercmd batch with client_ref chaining (group.create + plate.create + plate.assign_wells + step.create)
	ops := []tx.EditOp{
		{
			CommandID: "group.create",
			ClientRef: "grp1",
			Args: map[string]any{
				"name":  "Control",
				"color": "slate",
			},
		},
		{
			CommandID: "plate.create",
			ClientRef: "plt1",
			Args: map[string]any{
				"title":  "IF Plate",
				"format": 12,
			},
		},
		{
			CommandID: "plate.assign_wells",
			Args: map[string]any{
				"plate_id": "plt1",
				"group_id": "grp1",
				"wells":    []string{"A1", "A2", "A3"},
			},
		},
		{
			CommandID: "step.create",
			Args: map[string]any{
				"title":  "Fixation",
				"preset": "standard",
			},
		},
	}

	diff, err := h.Docs.PreviewEdit(doc.DiskHash, ops)
	if err != nil {
		t.Fatalf("PreviewEdit: %v", err)
	}
	if !strings.Contains(diff, "Control") || !strings.Contains(diff, "IF Plate") || !strings.Contains(diff, "Fixation") {
		t.Fatalf("unexpected diff:\n%s", diff)
	}

	res1, err := h.Docs.CommitEdit(doc.DiskHash, "batch-1", ops)
	if err != nil {
		t.Fatalf("CommitEdit: %v", err)
	}
	if res1.Deduplicated || res1.WritesCount != 1 {
		t.Fatalf("unexpected commit result: %+v", res1)
	}
	if res1.CreatedIDs["grp1"] == "" || res1.CreatedIDs["plt1"] == "" || len(res1.AffectedIDs) == 0 || len(res1.DiffSummary) == 0 {
		t.Fatalf("expected structured astercmd metadata in CommitResult, got %+v", res1)
	}

	// Idempotent replay
	res2, err := h.Docs.CommitEdit(doc.DiskHash, "batch-1", ops)
	if err != nil {
		t.Fatalf("CommitEdit replay: %v", err)
	}
	if !res2.Deduplicated {
		t.Fatalf("expected deduplicated replay, got %+v", res2)
	}

	// Mixed batch: astercmd doc.append_note + surgical anchor edit
	if err := os.WriteFile(docPath, []byte("Line 1\nLine 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc2, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	h2 := NewHost(doc2, tx.NewHarnessGate(dir, func(string) bool { return true }))
	mixed := []tx.EditOp{
		{Anchor: tx.HashlineTag(1, "Line 1"), Replacement: "Line One"},
		{CommandID: "doc.append_note", Args: map[string]any{"text": "Observed at 10x"}},
	}
	if _, err := h2.Docs.CommitEdit(doc2.DiskHash, "mixed-1", mixed); err != nil {
		t.Fatalf("mixed CommitEdit: %v", err)
	}
	got, _ := os.ReadFile(docPath)
	if !strings.Contains(string(got), "Line One") || !strings.Contains(string(got), "Observed at 10x") {
		t.Fatalf("unexpected mixed file content:\n%s", string(got))
	}
}

func TestModeLabFineGrainedAsterCmdShield(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "run.asterml")
	if err := os.WriteFile(docPath, []byte("# Run\n\nBody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(dir, func(string) bool { return true })
	gate.ModeLab = true
	h := NewHost(doc, gate)

	// AllowInLab command succeeds in ModeLab
	allowOps := []tx.EditOp{
		{CommandID: "doc.append_note", Args: map[string]any{"text": "Lab deviation recorded"}},
	}
	if _, err := h.Docs.PreviewEdit(doc.DiskHash, allowOps); err != nil {
		t.Fatalf("expected AllowInLab PreviewEdit to succeed in ModeLab, got: %v", err)
	}
	if _, err := h.Docs.CommitEdit(doc.DiskHash, "lab-note-1", allowOps); err != nil {
		t.Fatalf("expected AllowInLab CommitEdit to succeed in ModeLab, got: %v", err)
	}

	// Refresh doc hash after lab note commit
	if _, err := doc.RefreshContext(); err != nil {
		t.Fatal(err)
	}

	// Design-modifying command is blocked in ModeLab
	blockedCmd := []tx.EditOp{
		{CommandID: "group.create", Args: map[string]any{"name": "NewGroup"}},
	}
	if _, err := h.Docs.PreviewEdit(doc.DiskHash, blockedCmd); !errors.Is(err, tx.ErrModeLabShield) {
		t.Fatalf("expected ErrModeLabShield for group.create in ModeLab, got: %v", err)
	}

	// Raw anchor edit is blocked in ModeLab
	blockedRaw := []tx.EditOp{
		{Anchor: tx.HashlineTag(1, "# Run"), Replacement: "# Edited"},
	}
	if _, err := h.Docs.CommitEdit(doc.DiskHash, "lab-raw-1", blockedRaw); !errors.Is(err, tx.ErrModeLabShield) {
		t.Fatalf("expected ErrModeLabShield for raw anchor in ModeLab, got: %v", err)
	}
}

func TestBuiltinWorkspaceReads(t *testing.T) {
	dir := t.TempDir()
	metaDir := filepath.Join(dir, ".asterlab")
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format("2006-01-02")
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	in3Days := time.Now().AddDate(0, 0, 3).Format("2006-01-02")

	pantryLines := strings.Join([]string{
		`{"type":"reagent","id":"r1","name":"Anti-CD31","location":"-20C Box A","status":"opened","expires_on":"` + in3Days + `","remaining_qty":10,"low_stock_threshold":20,"qty_unit":"uL"}`,
		`{"type":"reagent","id":"r2","name":"Old BSA","location":"4C Shelf 2","status":"expired","expires_on":"` + yesterday + `","remaining_qty":50,"low_stock_threshold":10,"qty_unit":"mL"}`,
		`{"type":"vivarium","id":"v1","name":"C57BL/6J Cage 1","cage_code":"SPF-01","strain":"C57BL/6J","location":"Room 204","iacuc_expires_on":"` + in3Days + `"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(metaDir, "pantry.jsonl"), []byte(pantryLines), 0o644); err != nil {
		t.Fatal(err)
	}

	expPath := filepath.Join(dir, "exp-if.asterml")
	expBody := "---\ntitle: IF Staining\ndate: " + today + "\n---\n# IF Staining\n"
	if err := os.WriteFile(expPath, []byte(expBody), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := tx.OpenLiveDocument(expPath)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHost(doc, tx.NewHarnessGate(dir, nil))
	_ = context.Background()

	lowJSON, err := h.Workspace.ReadWorkspace("pantry://low", "", 0, 0)
	if err != nil {
		t.Fatalf("pantry://low: %v", err)
	}
	if !strings.Contains(lowJSON, "Anti-CD31") || strings.Contains(lowJSON, "Old BSA") {
		t.Fatalf("unexpected pantry://low output:\n%s", lowJSON)
	}

	expJSON, err := h.Workspace.ReadWorkspace("pantry://expired", "", 0, 0)
	if err != nil {
		t.Fatalf("pantry://expired: %v", err)
	}
	if !strings.Contains(expJSON, "Old BSA") || strings.Contains(expJSON, "Anti-CD31") {
		t.Fatalf("unexpected pantry://expired output:\n%s", expJSON)
	}

	vivJSON, err := h.Workspace.ReadWorkspace("vivarium://alerts", "", 0, 0)
	if err != nil {
		t.Fatalf("vivarium://alerts: %v", err)
	}
	if !strings.Contains(vivJSON, "SPF-01") {
		t.Fatalf("unexpected vivarium://alerts output:\n%s", vivJSON)
	}

	calJSON, err := h.Workspace.ReadWorkspace("calendar://upcoming?days=7", "", 0, 0)
	if err != nil {
		t.Fatalf("calendar://upcoming: %v", err)
	}
	if !strings.Contains(calJSON, "exp-if.asterml") || !strings.Contains(calJSON, "Anti-CD31") {
		t.Fatalf("unexpected calendar://upcoming output:\n%s", calJSON)
	}

	idxJSON, err := h.Workspace.ReadWorkspace("vault://index", "", 0, 0)
	if err != nil {
		t.Fatalf("vault://index: %v", err)
	}
	if !strings.Contains(idxJSON, "exp-if.asterml") {
		t.Fatalf("unexpected vault://index output:\n%s", idxJSON)
	}
}
