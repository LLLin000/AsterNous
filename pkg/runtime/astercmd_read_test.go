package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestReadTool_BuiltinWorkspaceURIs_And_EditTool_AsterCmd(t *testing.T) {
	vaultDir := t.TempDir()
	docPath := filepath.Join(vaultDir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("# Test Experiment\n\nInitial note.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vaultDir, func(string) bool { return true })
	hHost := astercore.NewHost(doc, gate)

	rt := &ReadTool{Doc: doc, Docs: hHost.Docs, Workspace: hHost.Workspace}
	ctx := context.Background()

	for _, uri := range []string{"cmd://list", "cmd://describe/group.create", "pantry://all", "calendar://upcoming", "timer://active", "vault://index"} {
		out, err := rt.InvokableRun(ctx, `{"uri":`+mustJSON(uri)+`}`)
		if err != nil {
			t.Fatalf("ReadTool(%s) failed: %v", uri, err)
		}
		if strings.TrimSpace(out) == "" {
			t.Fatalf("ReadTool(%s) returned empty output", uri)
		}
	}

	// End-to-end EditTool with scriptedModel executing in-process astercmd batch
	llm := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{
				ID: "tc-astercmd-1",
				Function: schema.FunctionCall{
					Name: "edit",
					Arguments: mustJSONObj(map[string]any{
						"uri":             "vault://exp.asterml",
						"expected_hash":   doc.DiskHash,
						"idempotency_key": "rt-astercmd-1",
						"ops": []map[string]any{
							{
								"command_id": "group.create",
								"client_ref": "g1",
								"args":       map[string]any{"name": "Treatment", "color": "teal"},
							},
							{
								"command_id": "plate.create",
								"client_ref": "p1",
								"args":       map[string]any{"title": "24-well", "format": 24},
							},
							{
								"command_id": "plate.assign_wells",
								"args":       map[string]any{"plate_id": "p1", "group_id": "g1", "wells": []string{"A1", "A2"}},
							},
						},
					}),
				},
			},
		}),
		schema.AssistantMessage("Created group Treatment and assigned A1, A2.", nil),
	}}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:     vaultDir,
		SessionID:     "s-astercmd",
		Model:         llm,
		Host:          hHost,
		Doc:           doc,
		Gate:          gate,
		AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := sess.Send(ctx, "Create a Treatment group and assign A1, A2 on a 24-well plate", "")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if res.PendingApproval == nil {
		t.Fatalf("expected PendingApproval for astercmd edit, got %+v", res)
	}
	res2, err := sess.RespondApproval(ctx, res.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval failed: %v", err)
	}
	if !strings.Contains(res2.Text, "Treatment") {
		t.Fatalf("unexpected reply: %q", res2.Text)
	}
	updated, _ := os.ReadFile(docPath)
	if !strings.Contains(string(updated), "Treatment") || !strings.Contains(string(updated), "24-well") {
		t.Fatalf("expected astercmd changes persisted to disk:\n%s", string(updated))
	}
}

func mustJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func mustJSONObj(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
