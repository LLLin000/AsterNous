package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/host"
)

type fakeActionWorkspaceHost struct {
	preparedReqs []host.ActionRequest
	committed    []*host.WorkspaceEditPrepared
}

func (f *fakeActionWorkspaceHost) ReadWorkspace(uri string, _ string, _, _ int) (string, error) {
	return `{"uri":"` + uri + `"}`, nil
}

func (f *fakeActionWorkspaceHost) PrepareWorkspaceAction(_ context.Context, req host.ActionRequest) (*host.WorkspaceEditPrepared, error) {
	f.preparedReqs = append(f.preparedReqs, req)
	return &host.WorkspaceEditPrepared{
		Action:      req.Action,
		Target:      req.Target,
		Summary:     "prepared " + req.Action,
		DiffPreview: "--- before\n+++ after\n+" + req.Action + " " + req.Target,
		Payload:     req.Params,
		Token:       "tok-" + req.Action,
	}, nil
}

func (f *fakeActionWorkspaceHost) CommitWorkspaceAction(_ context.Context, prepared *host.WorkspaceEditPrepared) (*host.WorkspaceEditResult, error) {
	f.committed = append(f.committed, prepared)
	return &host.WorkspaceEditResult{
		OK:          true,
		Action:      prepared.Action,
		Target:      prepared.Target,
		Summary:     "committed " + prepared.Action,
		AffectedIDs: []string{prepared.Target},
	}, nil
}

func TestDefaultActionRegistry_AllDomainsAndVerbs(t *testing.T) {
	reg := DefaultActionRegistry()
	expected := map[string][]string{
		"vivarium": {"create", "update", "delete", "split", "plan_batch", "weigh", "attrition", "apply_template", "shift_milestones", "toggle_milestone", "assign_experiment", "harvest_to_cryobox"},
		"pantry":   {"upsert", "batch_upsert", "delete", "dispense", "discard", "relocate", "deplete", "attach_manual", "box_upsert", "box_delete", "place_slots", "move_slot", "remove_slot", "export"},
		"calendar": {"create_event", "reschedule", "cascade_shift", "toggle_done"},
		"gallery":  {"update", "batch_update", "pick_best", "insert_to_doc"},
		"krt":      {"upsert_row", "delete_row", "sync_pantry", "export"},
		"timer":    {"start", "pause", "resume", "reset", "set"},
		"run":      {"check", "actual", "exclude_wells", "unblind"},
		"vault":    {"create", "mkdir", "rename", "move", "duplicate", "delete", "restore_trash", "save_template", "backup_zip", "seal"},
		"ui":       {"open", "select", "prefill_new", "set_mode", "undo", "redo", "export", "sync_lan", "pin"},
		"cfg":      {"set"},
	}

	for dom, verbs := range expected {
		for _, v := range verbs {
			name := dom + "." + v
			sp, ok := reg.Lookup(name)
			if !ok {
				t.Errorf("missing expected action %q in DefaultActionRegistry()", name)
				continue
			}
			if sp.Domain != dom || sp.Description == "" {
				t.Errorf("incomplete ActionSpec for %q: %+v", name, sp)
			}
		}
	}

	// Verify run.unblind & vault.seal enforce ForceApproval
	for _, mustForce := range []string{"run.unblind", "vault.seal"} {
		sp, ok := reg.Lookup(mustForce)
		if !ok || !sp.ForceApproval || sp.WriteTier != WriteTierApproval {
			t.Fatalf("%q must enforce WriteTierApproval + ForceApproval, got %+v", mustForce, sp)
		}
	}
}

func TestActTool_ValidationAutoApprovalAndCommit(t *testing.T) {
	ws := &fakeActionWorkspaceHost{}
	actTool := buildActTool(ws)
	ctx := context.Background()

	// 1. Unknown action in known domain gives self-healing list of matching domain actions.
	if _, err := actTool.PrepareWrite(ctx, "c1", `{"action":"vivarium.wiegh","target":"vivarium://cage/C-104"}`); err == nil || !strings.Contains(err.Error(), "UNKNOWN_ACTION") || !strings.Contains(err.Error(), "vivarium.weigh") {
		t.Fatalf("expected self-healing UNKNOWN_ACTION listing vivarium.weigh, got %v", err)
	}

	// 2. Invalid target URI is rejected with INVALID_URI.
	if _, err := actTool.PrepareWrite(ctx, "c2", `{"action":"vivarium.weigh","target":"not-a-uri"}`); err == nil || !strings.Contains(err.Error(), "INVALID_URI") {
		t.Fatalf("expected INVALID_URI for bad target, got %v", err)
	}

	// 3. Host not implementing WorkspaceActionHost returns ACTION_HOST_UNAVAILABLE.
	readOnlyTool := buildActTool(&fakeWorkspaceMutateHost{})
	if _, err := readOnlyTool.PrepareWrite(ctx, "c3", `{"action":"timer.start","target":"timer://bench"}`); err == nil || !strings.Contains(err.Error(), "ACTION_HOST_UNAVAILABLE") {
		t.Fatalf("expected ACTION_HOST_UNAVAILABLE, got %v", err)
	}

	// 4. WriteTierAuto (timer.start) executes immediately without approval checkpoint.
	pwAuto, err := actTool.PrepareWrite(ctx, "c4", `{"action":"timer.start","target":"timer://bench","params":{"minutes":15}}`)
	if err != nil {
		t.Fatalf("timer.start failed: %v", err)
	}
	if pwAuto == nil || pwAuto.BlockedOutput == "" || len(ws.committed) != 1 || ws.committed[0].Action != "timer.start" {
		t.Fatalf("expected immediate commit for WriteTierAuto timer.start, got pw=%+v committed=%d", pwAuto, len(ws.committed))
	}

	// 5. WriteTierApproval (vivarium.weigh) prepares PendingWrite and commits cleanly on approval.
	pwApp, err := actTool.PrepareWrite(ctx, "c5", `{"action":"vivarium.weigh","target":"vivarium://cage/C-104","params":{"weight_g":24.1}}`)
	if err != nil {
		t.Fatalf("vivarium.weigh PrepareWrite failed: %v", err)
	}
	if pwApp == nil || pwApp.BlockedOutput != "" || pwApp.PreparedAction == nil || pwApp.DiffPreview == "" {
		t.Fatalf("expected suspended PendingWrite for WriteTierApproval vivarium.weigh, got %+v", pwApp)
	}
	if len(ws.committed) != 1 {
		t.Fatalf("WriteTierApproval must not commit during PrepareWrite, committed=%d", len(ws.committed))
	}
	out, err := actTool.CommitWrite(ctx, pwApp)
	if err != nil || !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"vivarium.weigh"`) || len(ws.committed) != 2 {
		t.Fatalf("CommitWrite failed: out=%q err=%v committed=%d", out, err, len(ws.committed))
	}

	// 6. DeclineWrite returns structured DECLINED_BY_USER JSON.
	decOut, err := actTool.DeclineWrite(ctx, pwApp)
	if err != nil || !strings.Contains(decOut, "DECLINED_BY_USER") {
		t.Fatalf("unexpected DeclineWrite output: %q err=%v", decOut, err)
	}
}

func TestActTool_ForcedApprovalForVaultSealAndRunUnblindEvenInAutoEditMode(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ws := &fakeActionWorkspaceHost{}
	ctx := context.Background()

	// Even with ApprovalAutoEdit and a vault:// target (which normally auto-approves),
	// vault.seal MUST suspend for explicit user approval!
	llm := &hookScriptModel{
		handler: func(step int, msgs []*schema.Message) *schema.Message {
			if step == 0 {
				return schema.AssistantMessage("", []schema.ToolCall{
					{
						ID:   "tc-seal",
						Type: "function",
						Function: schema.FunctionCall{
							Name:      "act",
							Arguments: `{"action":"vault.seal","target":"vault://exp.md","params":{"signer":"Dr. Lin"}}`,
						},
					},
				})
			}
			return schema.AssistantMessage("Sealed after explicit user approval.", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:    vault,
		SessionID:    "s-force-seal",
		DocID:        "exp-01",
		Goal:         "seal test",
		Model:        llm,
		Doc:          doc,
		Gate:         gate,
		Router:       router,
		ApprovalMode: ApprovalAutoEdit,
		Host:         &host.Host{Workspace: ws},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	res1, err := sess.Send(ctx, "Seal exp.md", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res1.PendingApproval == nil {
		t.Fatal("expected vault.seal to suspend for explicit approval even under ApprovalAutoEdit")
	}
	if len(ws.committed) != 0 {
		t.Fatalf("vault.seal must NOT commit before approval, committed=%d", len(ws.committed))
	}

	res2, err := sess.RespondApproval(ctx, res1.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval: %v", err)
	}
	if res2.PendingApproval != nil || len(ws.committed) != 1 || ws.committed[0].Action != "vault.seal" {
		t.Fatalf("expected vault.seal commit after approval, res=%+v committed=%+v", res2, ws.committed)
	}

	// Verify run.unblind also forces approval even under ApprovalAutoEdit.
	stepUnblind := 0
	sessUnblind, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "s-force-unblind",
		DocID:     "exp-01",
		Goal:      "unblind test",
		Model: &hookScriptModel{
			handler: func(_ int, _ []*schema.Message) *schema.Message {
				stepUnblind++
				if stepUnblind == 1 {
					return schema.AssistantMessage("", []schema.ToolCall{
						{
							ID:   "tc-unblind",
							Type: "function",
							Function: schema.FunctionCall{
								Name:      "act",
								Arguments: `{"action":"run.unblind","target":"run://current","params":{"reason":"data locked"}}`,
							},
						},
					})
				}
				return schema.AssistantMessage("Unblinded after approval.", nil)
			},
		},
		Doc:          doc,
		Gate:         gate,
		Router:       router,
		ApprovalMode: ApprovalAutoEdit,
		Host:         &host.Host{Workspace: ws},
	})
	if err != nil {
		t.Fatalf("OpenSession unblind: %v", err)
	}
	defer sessUnblind.Close()

	uRes1, err := sessUnblind.Send(ctx, "Unblind groups", "")
	if err != nil {
		t.Fatalf("Send unblind: %v", err)
	}
	if uRes1.PendingApproval == nil {
		t.Fatal("expected run.unblind to suspend for explicit approval even under ApprovalAutoEdit")
	}
	uRes2, err := sessUnblind.RespondApproval(ctx, uRes1.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval unblind: %v", err)
	}
	if uRes2.PendingApproval != nil || len(ws.committed) != 2 || ws.committed[1].Action != "run.unblind" {
		t.Fatalf("expected run.unblind commit after approval, res=%+v committed=%+v", uRes2, ws.committed)
	}
}

func TestReadTool_HelpActionsProgressiveDisclosure(t *testing.T) {
	rt := &ReadTool{}
	ctx := context.Background()

	// 1. Overview: read("help://actions")
	allJSON, err := rt.InvokableRun(ctx, `{"uri":"help://actions"}`)
	if err != nil {
		t.Fatalf("read(help://actions) failed: %v", err)
	}
	var overview struct {
		TotalActions int `json:"total_actions"`
		Domains      []struct {
			Domain  string   `json:"domain"`
			Actions []string `json:"actions"`
		} `json:"domains"`
	}
	if err := json.Unmarshal([]byte(allJSON), &overview); err != nil {
		t.Fatalf("unmarshal help://actions: %v", err)
	}
	if overview.TotalActions < 60 || len(overview.Domains) != 11 {
		t.Fatalf("expected >=60 actions across 11 domains (incl. mermaid), got %d across %d", overview.TotalActions, len(overview.Domains))
	}

	// 2. Domain detail: read("help://actions/vivarium")
	vivJSON, err := rt.InvokableRun(ctx, `{"uri":"help://actions/vivarium"}`)
	if err != nil {
		t.Fatalf("read(help://actions/vivarium) failed: %v", err)
	}
	if !strings.Contains(vivJSON, "vivarium.harvest_to_cryobox") || !strings.Contains(vivJSON, "params_hint") {
		t.Fatalf("unexpected help://actions/vivarium output: %s", vivJSON)
	}

	// 3. Unknown domain gives self-healing error listing available domains
	if _, err := rt.InvokableRun(ctx, `{"uri":"help://actions/nonexistent"}`); err == nil || !strings.Contains(err.Error(), "UNKNOWN_DOMAIN") || !strings.Contains(err.Error(), "vivarium") {
		t.Fatalf("expected UNKNOWN_DOMAIN error listing available domains, got %v", err)
	}
}
