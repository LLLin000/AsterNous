package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestOpenSession_WALRecoveryOnBoot(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	// Seed a PENDING WAL record whose NextHash is the current file content:
	// a crash after atomic write. OpenSession -> Gate.Recover must reconcile
	// it to COMMITTED.
	walDir := filepath.Join(vault, ".asterlab", "tx")
	if err := os.MkdirAll(walDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := tx.WALRecord{
		TxID: "tx-recover-1", IdempotencyKey: "idem-recover", DocPath: docPath,
		PrevHash: strings.Repeat("0", 64), NextHash: doc.DiskHash, State: tx.WALPending,
	}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(walDir, "wal.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	sess, err := OpenSession(context.Background(), SessionConfig{
		VaultRoot: vault, SessionID: "s-wal", DocID: "exp-01", Goal: "IF",
		Model: &scriptedModel{}, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if sess.Config.MaxMessagesBeforeCompact != 12 {
		t.Fatalf("expected default MaxMessagesBeforeCompact=12, got %d", sess.Config.MaxMessagesBeforeCompact)
	}

	raw, err := os.ReadFile(filepath.Join(walDir, "wal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var last tx.WALRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if err := json.Unmarshal([]byte(line), &last); err != nil {
			t.Fatal(err)
		}
	}
	if last.State != tx.WALCommitted {
		t.Fatalf("expected WAL reconciled to COMMITTED on boot, got %q (%s)", last.State, raw)
	}
}

func TestSession_SendApprovalResumeBranchRewindSteerTrace(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	editArgs := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-session-1","ops":[{"TargetBlockID":"calc-1","Field":"replicates","Value":"4"}]}`, doc.DiskHash)
	llm := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "edit", Arguments: editArgs}},
		}),
		schema.AssistantMessage("已完成修改并落盘。", nil),
	}}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-session-1", DocID: "exp-01", Goal: "优化复孔",
		Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	evCh, _ := sess.Harness.Bus.Subscribe(64)
	res, err := sess.Send(ctx, "把 replicates 改为 4", "calc-1")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.PendingApproval == nil {
		t.Fatalf("expected PendingApproval, got %+v", res)
	}
	if res.PendingApproval.InterruptID == "" || res.PendingApproval.DiffPreview == "" || !strings.Contains(res.PendingApproval.DiffPreview, "replicates: 4") {
		t.Fatalf("bad pending approval: %+v", res.PendingApproval)
	}
	if res.PendingApproval.ExpectedHash != doc.DiskHash {
		t.Fatalf("approval ExpectedHash %q != doc hash %q", res.PendingApproval.ExpectedHash, doc.DiskHash)
	}
	if gate.DiskWrites != 0 {
		t.Fatalf("edit wrote to disk before approval!")
	}
	// EventBus must have carried TurnStarted + ApprovalRequired (with diff).
	sawStarted, sawApproval := false, false
drain:
	for {
		select {
		case ev := <-evCh:
			switch ev.Kind {
			case control.EventTurnStarted:
				sawStarted = true
			case control.EventApprovalRequired:
				sawApproval = true
				if ev.InterruptID != res.PendingApproval.InterruptID || !strings.Contains(ev.DiffPreview, "replicates: 4") {
					t.Fatalf("bad ApprovalRequired event: %+v", ev)
				}
			}
		default:
			break drain
		}
	}
	if !sawStarted || !sawApproval {
		t.Fatalf("bus events missing: started=%v approval=%v", sawStarted, sawApproval)
	}

	res2, err := sess.RespondApproval(ctx, res.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval: %v", err)
	}
	if res2.PendingApproval != nil || !strings.Contains(res2.Text, "已完成修改") {
		t.Fatalf("bad resume result: %+v", res2)
	}
	if gate.DiskWrites != 1 {
		t.Fatalf("expected 1 disk write after approval, got %d", gate.DiskWrites)
	}
	got, _ := os.ReadFile(docPath)
	if !strings.Contains(string(got), "replicates: 4") {
		t.Fatalf("file not edited:\n%s", got)
	}

	// SessionTree: user + assistant history, then Branch/Rewind move the leaf
	// without erasing entries.
	hist, err := sess.History()
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	kinds := map[string]bool{}
	for _, e := range hist {
		kinds[e.Kind] = true
		if e.Kind == "user" && userID == "" {
			userID = e.ID
		}
	}
	if userID == "" || !kinds["assistant"] {
		t.Fatalf("expected user+assistant in history, got %+v", hist)
	}
	branchID, err := sess.Branch(userID, "alt")
	if err != nil {
		t.Fatalf("Branch: %v", err)
	}
	if branchID == "" {
		t.Fatal("Branch returned empty id")
	}
	if err := sess.Rewind(userID); err != nil {
		t.Fatalf("Rewind: %v", err)
	}
	if leaf := sess.Harness.Tree.ActiveLeaf(); leaf != userID {
		t.Fatalf("expected active leaf rewound to %q, got %q", userID, leaf)
	}

	// Steer is drained into the next Send's last user message.
	sess.Steer("注意复孔数量")
	res3, err := sess.Send(ctx, "继续", "")
	if err != nil {
		t.Fatalf("Send after steer: %v", err)
	}
	if res3.PendingApproval != nil {
		t.Fatalf("unexpected pending approval: %+v", res3.PendingApproval)
	}
	if sess.Harness.Steering.HasPending() {
		t.Fatal("steering message was not drained by Send")
	}

	sum, err := sess.TraceSummary()
	if err != nil {
		t.Fatalf("TraceSummary: %v", err)
	}
	if sum.TotalEvents == 0 || sum.ToolCalls == 0 {
		t.Fatalf("expected llm+tool trace events, got %+v", sum)
	}
	events, err := sess.Harness.Trace.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	sawApprovalTrace := false
	for _, e := range events {
		if e.Kind == "approval" {
			sawApprovalTrace = true
		}
	}
	if !sawApprovalTrace {
		t.Fatalf("expected approval TraceEvent, got %+v", events)
	}
}
