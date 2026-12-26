package astercore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestApplyHybridOpsPreservesTargetBlockIDForAsterCmd(t *testing.T) {
	src := strings.Join([]string{
		"---",
		`asterml: "2.1"`,
		"title: Run Test",
		"---",
		"",
		"# 步骤 1：加样",
		"",
		"```asterlab",
		"kind: checklist",
		"schema: 1",
		"id: chk-1",
		"title: 加样核对",
		"items:",
		"  - id: item-1",
		"    label: 校验枪头",
		"    done: false",
		"```",
		"",
		"```asterlab",
		"kind: plate",
		"schema: 1",
		"id: plate-1",
		"format: 96",
		"groups: {}",
		"```",
		"",
	}, "\n")

	// 1. lab.check with TargetBlockID instead of explicit args.module_id
	res, err := ApplyOpsWithMeta(src, []tx.EditOp{{
		CommandID:     "lab.check",
		TargetBlockID: "chk-1",
		Args: map[string]any{
			"item_id": "item-1",
			"done":    true,
		},
	}}, true)
	if err != nil {
		t.Fatalf("lab.check with TargetBlockID failed: %v", err)
	}
	if !strings.Contains(res.NextSource, "done: true") {
		t.Fatalf("expected done: true in NextSource, got:\n%s", res.NextSource)
	}

	// 2. lab.plate_exclude with TargetBlockID instead of explicit args.plate_id
	res2, err := ApplyOpsWithMeta(res.NextSource, []tx.EditOp{{
		CommandID:     "lab.plate_exclude",
		TargetBlockID: "plate-1",
		Args: map[string]any{
			"wells":    []any{"A1", "B2"},
			"excluded": true,
		},
	}}, true)
	if err != nil {
		t.Fatalf("lab.plate_exclude with TargetBlockID failed: %v", err)
	}
	if !strings.Contains(res2.NextSource, "A1") || !strings.Contains(res2.NextSource, "B2") {
		t.Fatalf("expected excluded wells A1/B2 in NextSource, got:\n%s", res2.NextSource)
	}
}

func TestReadBuiltinWorkspaceVaultFilesAndFile(t *testing.T) {
	dir := t.TempDir()
	expPath := filepath.Join(dir, "elisa.asterml")
	content := "---\nasterml: \"2.1\"\ntitle: ELISA Assay\n---\n\n# Step 1\nAdd 100 uL sample\n"
	if err := os.WriteFile(expPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	outList, err := ReadBuiltinWorkspace(dir, "vault://files?q=elisa", "", 0, 10)
	if err != nil {
		t.Fatalf("ReadBuiltinWorkspace(vault://files) failed: %v", err)
	}
	if !strings.Contains(outList, "elisa.asterml") {
		t.Fatalf("expected elisa.asterml in vault://files response, got: %s", outList)
	}

	outFile, err := ReadBuiltinWorkspace(dir, "vault://file/elisa.asterml", "", 0, 0)
	if err != nil {
		t.Fatalf("ReadBuiltinWorkspace(vault://file/elisa.asterml) failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(outFile), &parsed); err != nil {
		t.Fatalf("unmarshal vault://file response: %v", err)
	}
	if parsed["rel_path"] != "elisa.asterml" || !strings.Contains(parsed["content"].(string), "Add 100 uL sample") {
		t.Fatalf("unexpected vault://file payload: %+v", parsed)
	}
}
