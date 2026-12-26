package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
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
	if sess.Config.MaxMessagesBeforeCompact != 60 {
		t.Fatalf("expected default MaxMessagesBeforeCompact=60, got %d", sess.Config.MaxMessagesBeforeCompact)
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
		Model: llm, Doc: doc, Gate: gate, Router: router, AlwaysAskEdit: true,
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

// --- P0-2/P1 tests ---

func toolInfoJSON(t *testing.T, info *schema.ToolInfo) string {
	t.Helper()
	js, err := info.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatalf("ToJSONSchema: %v", err)
	}
	b, err := json.Marshal(js)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	return string(b)
}

func TestStrictToolSchemas(t *testing.T) {
	ctx := context.Background()
	readInfo, _ := (&ReadTool{}).Info(ctx)
	for _, k := range []string{`"uri"`, `"section"`, `"offset"`, `"limit"`, `"query"`} {
		if !strings.Contains(toolInfoJSON(t, readInfo), k) {
			t.Fatalf("read schema missing %s: %s", k, toolInfoJSON(t, readInfo))
		}
	}
	calcInfo, _ := (&CalcTool{}).Info(ctx)
	cs := toolInfoJSON(t, calcInfo)
	for _, k := range []string{`"expr"`, `"display_unit"`, `"vars"`, `"value"`, `"unit"`} {
		if !strings.Contains(cs, k) {
			t.Fatalf("calc schema missing %s: %s", k, cs)
		}
	}
	vizTool := NewVizTool(nil)
	vizInfo, _ := vizTool.Info(ctx)
	vs := toolInfoJSON(t, vizInfo)
	for _, k := range []string{`"action"`, `"catalog"`, `"schema"`, `"compose"`, `"patch"`, `"compile_to"`, `"scene_id"`, `"component"`, `"spec"`, `"id"`, `"title"`, `"groups"`, `"inputs"`, `"derived"`, `"constraints"`, `"input_id"`, `"value"`} {
		if !strings.Contains(vs, k) {
			t.Fatalf("viz schema missing %s: %s", k, vs)
		}
	}
	editInfo, _ := (&EditTool{}).Info(ctx)
	es := toolInfoJSON(t, editInfo)
	for _, k := range []string{`"uri"`, `"expected_hash"`, `"idempotency_key"`, `"ops"`, `"anchor"`, `"replacement"`, `"target_block_id"`, `"field"`, `"value"`} {
		if !strings.Contains(es, k) {
			t.Fatalf("edit schema missing %s: %s", k, es)
		}
	}
	// catalog/schema actions actually run.
	out, err := vizTool.InvokableRun(ctx, `{"action":"catalog"}`)
	if err != nil || !strings.Contains(out, "calculator") {
		t.Fatalf("viz catalog: out=%q err=%v", out, err)
	}
	out, err = vizTool.InvokableRun(ctx, `{"action":"schema"}`)
	if err != nil || !strings.Contains(out, "inputs") || !strings.Contains(out, "constraints") {
		t.Fatalf("viz schema: out=%q err=%v", out, err)
	}
	// Structured error on validation failure.
	if _, err := vizTool.InvokableRun(ctx, `{"action":"bogus"}`); err == nil || !strings.Contains(err.Error(), "[INVALID_ARGS]") || !strings.Contains(err.Error(), "hint:") {
		t.Fatalf("expected coded viz error, got %v", err)
	}
}

func TestPreExecutionBudgetBlock(t *testing.T) {
	ctx := context.Background()
	budget := control.NewBudgetGuard(control.BudgetConfig{MaxToolSteps: 1})
	budget.RecordStep(0) // steps=1 >= MaxToolSteps=1
	ct := &CalcTool{Telemetry: &toolTelemetry{Budget: budget}}
	out, err := ct.InvokableRun(ctx, `{"expr":"1 + 1"}`)
	if err == nil || !strings.Contains(err.Error(), "BUDGET_EXCEEDED") {
		t.Fatalf("expected pre-execution budget block, got out=%q err=%v", out, err)
	}
	if out != "" {
		t.Fatalf("tool body must not run when budget exhausted, got %q", out)
	}
	// Token-limit variant.
	b2 := control.NewBudgetGuard(control.BudgetConfig{MaxToolSteps: 100, MaxSessionTokens: 10})
	b2.RecordStep(10)
	ct2 := &CalcTool{Telemetry: &toolTelemetry{Budget: b2}}
	if _, err := ct2.InvokableRun(ctx, `{"expr":"1 + 1"}`); err == nil || !strings.Contains(err.Error(), "BUDGET_EXCEEDED") {
		t.Fatalf("expected token budget block, got %v", err)
	}
	// And a fresh budget lets the same call through.
	ct3 := &CalcTool{Telemetry: &toolTelemetry{Budget: control.NewBudgetGuard(control.BudgetConfig{MaxToolSteps: 10})}}
	if out, err := ct3.InvokableRun(ctx, `{"expr":"1 + 1"}`); err != nil || out == "" {
		t.Fatalf("fresh budget should allow calc, out=%q err=%v", out, err)
	}
}

func TestCrossProcessApprovalRecovery(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()
	editArgs := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-xproc-1","ops":[{"target_block_id":"calc-1","field":"replicates","value":"4"}]}`, doc.DiskHash)
	llm1 := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "edit", Arguments: editArgs}},
		}),
		schema.AssistantMessage("已完成修改并落盘。", nil),
	}}
	sess1, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-xproc", DocID: "exp-01", Goal: "优化复孔",
		Model: llm1, Doc: doc, Gate: gate, Router: router, AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatalf("OpenSession#1: %v", err)
	}
	res, err := sess1.Send(ctx, "把 replicates 改为 4", "calc-1")
	if err != nil {
		t.Fatalf("Send#1: %v", err)
	}
	if res.PendingApproval == nil {
		t.Fatalf("expected PendingApproval, got %+v", res)
	}
	pendingFile := filepath.Join(vault, ".asterlab", "sessions", "s-xproc.pending.json")
	if _, err := os.Stat(pendingFile); err != nil {
		t.Fatalf("pending approval file not persisted: %v", err)
	}
	interruptID := res.PendingApproval.InterruptID
	sess1.Close()
	if gate.DiskWrites != 0 {
		t.Fatalf("edit wrote to disk before approval!")
	}
	// Fresh "process": new doc/gate/model, same vault+session.
	doc2, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate2 := tx.NewHarnessGate(vault, nil)
	llm2 := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("已完成修改并落盘。", nil),
	}}
	sess2, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-xproc", DocID: "exp-01", Goal: "优化复孔",
		Model: llm2, Doc: doc2, Gate: gate2, Router: router,
	})
	if err != nil {
		t.Fatalf("OpenSession#2: %v", err)
	}
	defer sess2.Close()
	pend := sess2.PendingApproval()
	if pend == nil {
		t.Fatal("expected recovered PendingApproval in fresh session")
	}
	if pend.InterruptID != interruptID {
		t.Fatalf("recovered interrupt %q != original %q", pend.InterruptID, interruptID)
	}
	res2, err := sess2.RespondApproval(ctx, pend.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval after recovery: %v", err)
	}
	if res2.PendingApproval != nil || !strings.Contains(res2.Text, "已完成修改") {
		t.Fatalf("bad resume result: %+v", res2)
	}
	if gate2.DiskWrites != 1 {
		t.Fatalf("expected 1 disk write after approval, got %d", gate2.DiskWrites)
	}
	got, _ := os.ReadFile(docPath)
	if !strings.Contains(string(got), "replicates: 4") {
		t.Fatalf("file not edited:\n%s", got)
	}
	if _, err := os.Stat(pendingFile); !os.IsNotExist(err) {
		t.Fatalf("pending file should be deleted after RespondApproval, stat err=%v", err)
	}
	if sess2.PendingApproval() != nil {
		t.Fatal("PendingApproval should be nil after approval")
	}
}

type streamingModel struct{}

func (m *streamingModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return schema.AssistantMessage("a-b-c", nil), nil
}
func (m *streamingModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	sr, sw := schema.Pipe[*schema.Message](3)
	go func() {
		for _, chunk := range []string{"a-", "b-", "c"} {
			sw.Send(schema.AssistantMessage(chunk, nil), nil)
		}
		sw.Close()
	}()
	return sr, nil
}
func (m *streamingModel) WithTools(_ []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestIncrementalStreamingDeltas(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-stream", DocID: "exp-01", Goal: "stream",
		Model: &streamingModel{}, Doc: doc, Gate: gate, Router: router, EnableStreaming: true,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	evCh, _ := sess.Harness.Bus.Subscribe(64)
	res, err := sess.Send(ctx, "stream please", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.Text != "a-b-c" {
		t.Fatalf("expected reassembled streaming text, got %q (reasoning=%q)", res.Text, res.Reasoning)
	}
	deltas := 0
	var texts []string
	evChVal := reflect.ValueOf(evCh)
	for evChVal.Len() > 0 {
		v, _ := evChVal.Recv()
		ev := v.Interface().(control.HarnessEvent)
		if ev.Kind == control.EventTextDelta {
			deltas++
			texts = append(texts, ev.Text)
		}
	}
	if deltas == 0 || deltas == 1 {
		t.Fatalf("expected multiple EventTextDelta, got %d %q", deltas, texts)
	}
	if strings.Join(texts, "") != "a-b-c" {
		t.Fatalf("deltas do not reassemble to res.Text: %q", texts)
	}
}

type captureModel struct {
	mu   sync.Mutex
	last []*schema.Message
}

func (m *captureModel) Generate(_ context.Context, in []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.last = in
	m.mu.Unlock()
	return schema.AssistantMessage("seen", nil), nil
}
func (m *captureModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](1)
	sw.Send(msg, nil)
	sw.Close()
	return sr, nil
}
func (m *captureModel) WithTools(_ []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestMultimodalSendContent(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()
	capm := &captureModel{}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-multi", DocID: "exp-01", Goal: "multi",
		Model: capm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	_, err = sess.SendContent(ctx, "look at this", []Attachment{
		{Kind: "image", MIMEType: "image/png", Data: []byte("fakepng")},
		{Kind: "text", Data: []byte("a note")},
	}, "")
	if err != nil {
		t.Fatalf("SendContent: %v", err)
	}
	capm.mu.Lock()
	msgs := capm.last
	capm.mu.Unlock()
	var user *schema.Message
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == schema.User {
			user = msgs[i]
			break
		}
	}
	if user == nil {
		t.Fatal("model never received a user message")
	}
	if len(user.UserInputMultiContent) == 0 {
		t.Fatalf("image attachment did not reach UserInputMultiContent: %+v", user)
	}
	var img *schema.MessageInputPart
	for i := range user.UserInputMultiContent {
		if user.UserInputMultiContent[i].Type == schema.ChatMessagePartTypeImageURL {
			img = &user.UserInputMultiContent[i]
		}
	}
	if img == nil || img.Image == nil {
		t.Fatalf("no image part in UserInputMultiContent: %+v", user.UserInputMultiContent)
	}
	wantB64 := base64.StdEncoding.EncodeToString([]byte("fakepng"))
	if img.Image.Base64Data == nil || *img.Image.Base64Data != wantB64 {
		t.Fatalf("image Base64Data mismatch: %+v want %q", img.Image, wantB64)
	}
	if img.Image.MIMEType != "image/png" {
		t.Fatalf("image MIMEType mismatch: %q", img.Image.MIMEType)
	}
}

type spyHost struct {
	inspectCalled bool
	calcCalled    bool
	vizCalled     bool
	editCalled    bool
	hash          string
}

func (s *spyHost) Path() string                             { return "spy.asterml" }
func (s *spyHost) DiskHash() string                         { return s.hash }
func (s *spyHost) Dirty() bool                              { return false }
func (s *spyHost) ModeLab() bool                            { return false }
func (s *spyHost) RefreshContext() (tx.ContextNotice, error) { return tx.ContextNotice{}, nil }
func (s *spyHost) Recover() (int, error)                    { return 0, nil }
func (s *spyHost) Inspect(uri string) (string, error) {
	s.inspectCalled = true
	return "spy-inspect:" + uri, nil
}
func (s *spyHost) PreviewEdit(expectedHash string, ops []tx.EditOp) (string, error) {
	return "--- spy\n+++ spy\n", nil
}
func (s *spyHost) CommitEdit(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	s.editCalled = true
	return tx.CommitResult{NewHash: "newhash"}, nil
}
func (s *spyHost) Eval(expr string, vars map[string]host.QuantityInput, displayUnit string) (host.ComputeResult, error) {
	s.calcCalled = true
	return host.ComputeResult{Formatted: "42 mL", Base: 42, Dim: "volume"}, nil
}
func (s *spyHost) Catalog() (string, error) {
	s.vizCalled = true
	return `[{"name":"calculator","description":"spy"}]`, nil
}
func (s *spyHost) Schema(string) (string, error)                    { return "{}", nil }
func (s *spyHost) Compose(string, json.RawMessage) (string, error) { return "{}", nil }
func (s *spyHost) Patch(string, string, float64) (string, error)   { return "{}", nil }
func (s *spyHost) CompileToAsterML(string) (string, error)         { return "", nil }

type spyToolModel struct {
	step int
}

func (m *spyToolModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.step++
	switch m.step {
	case 1:
		return schema.AssistantMessage("", []schema.ToolCall{
			{ID: "c1", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current/objects"}`}},
			{ID: "c3", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"viz://catalog"}`}},
		}), nil
	default:
		return schema.AssistantMessage("done via injected host", nil), nil
	}
}
func (m *spyToolModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, fmt.Errorf("unused")
}
func (m *spyToolModel) WithTools(_ []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestCustomHostInjection(t *testing.T) {
	vault, _, _, _, router := setupRuntimeEnv(t)
	spy := &spyHost{hash: "h1"}
	ctx := context.Background()
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "s-spy",
		DocID:     "spy",
		Goal:      "verify host injection",
		Model:     &spyToolModel{},
		Host:      &host.Host{Docs: spy, Compute: spy, Viz: spy},
		Router:    router,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	res, err := sess.Send(ctx, "inspect and list viz catalog", "")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !strings.Contains(res.Text, "done via injected host") {
		t.Fatalf("unexpected response: %q", res.Text)
	}
	if !spy.inspectCalled {
		t.Fatalf("expected injected Docs host hook called, got inspect=%v", spy.inspectCalled)
	}
	// Verify standalone CalcTool & deprecated VizTool wrappers still route to injected hosts.
	ct := &CalcTool{Compute: spy}
	if _, err := ct.InvokableRun(ctx, `{"expr":"1 + 1"}`); err != nil {
		t.Fatalf("CalcTool with spy ComputeHost failed: %v", err)
	}
	if !spy.calcCalled {
		t.Fatal("expected injected ComputeHost hook called via CalcTool")
	}
	vt := &VizTool{Viz: spy}
	if _, err := vt.InvokableRun(ctx, `{"action":"catalog"}`); err != nil {
		t.Fatalf("VizTool with spy VizHost failed: %v", err)
	}
	if !spy.vizCalled {
		t.Fatal("expected injected VizHost hook called via VizTool")
	}
}
