package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type scriptedModel struct {
	mu    sync.Mutex
	idx   int
	steps []*schema.Message
}

func (m *scriptedModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.idx >= len(m.steps) {
		return schema.AssistantMessage("done", nil), nil
	}
	msg := m.steps[m.idx]
	m.idx++
	return msg, nil
}

func (m *scriptedModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](1)
	sw.Send(msg, nil)
	sw.Close()
	return sr, nil
}

func (m *scriptedModel) WithTools(_ []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

const sampleAsterML = `# 免疫荧光实验

` + "```calculator\nid: calc-1\nreplicates: 3\nvol_per_well: 100 uL\n```" + "\n"

func setupRuntimeEnv(t *testing.T) (string, string, *tx.LiveDocument, *tx.HarnessGate, *source.Router) {
	t.Helper()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp.asterml")
	if err := os.WriteFile(docPath, []byte(sampleAsterML), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, nil)
	router := source.NewRouter(source.RouterConfig{
		VaultRoot: vault,
		SpillDir:  filepath.Join(vault, ".asterlab", "cache", "spill"),
	})
	return vault, docPath, doc, gate, router
}

func TestRuntime_EndToEnd_FourPrimitives_ApproveAndResumeFromDisk(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// Verify WorkspaceLedger + L0-L5 Context Assembly.
	wl, err := OpenWorkspaceLedger(vault, "exp-01", "优化免疫荧光复孔与配制体积")
	if err != nil {
		t.Fatal(err)
	}
	if err := wl.Upsert(WorkspaceEntry{ID: "c1", Kind: StateUserConstraint, Summary: "次日 20:00 扫片"}); err != nil {
		t.Fatal(err)
	}
	if err := wl.Upsert(WorkspaceEntry{ID: "r1", Kind: StateRejectedOption, Summary: "否决 1:50 一抗稀释"}); err != nil {
		t.Fatal(err)
	}
	assembled, _, err := AssembleContext(wl, doc, "calc-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(assembled, "次日 20:00 扫片") || !strings.Contains(assembled, "否决 1:50 一抗稀释") {
		t.Fatalf("assembled context missing L1 invariants:\n%s", assembled)
	}

	editArgs := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-rt-1","ops":[{"TargetBlockID":"calc-1","Field":"replicates","Value":"4"}]}`, doc.DiskHash)
	vizArgs := `{"action":"compose","scene_id":"s1","spec":{"ID":"dose","Title":"用量","Groups":["Control","Low"],"Inputs":[{"ID":"groups","Value":2,"Unit":"group"},{"ID":"replicates","Value":4,"Unit":"well"},{"ID":"vol","Value":100,"Unit":"uL"}],"Derived":[{"ID":"total","Expr":"groups * replicates * vol","DisplayUnit":"uL"}]}}`

	llm1 := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.asterml"}`}},
			{ID: "tc2", Function: schema.FunctionCall{Name: "calc", Arguments: `{"expr":"4 * 3 * 100 uL * 1.2","display_unit":"mL"}`}},
			{ID: "tc3", Function: schema.FunctionCall{Name: "viz", Arguments: vizArgs}},
		}),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc4", Function: schema.FunctionCall{Name: "edit", Arguments: editArgs}},
		}),
	}}

	h1, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, Model: llm1, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	iter := h1.Runner.Query(ctx, "read, calc, viz, then edit replicates to 4", adk.WithCheckPointID("cp-rt-1"))
	var toolIntID string
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatalf("unexpected error: %v", ev.Err)
		}
		if id := ExtractToolInterruptID(ev); id != "" {
			toolIntID = id
		}
	}
	if toolIntID == "" {
		t.Fatal("expected edit to trigger Harness Gate StatefulInterrupt")
	}
	if gate.DiskWrites != 0 {
		t.Fatalf("edit wrote to disk before approval!")
	}

	// Simulated restart: fresh LiveDocument, fresh HarnessGate, fresh ScientificHarness over same disk CheckPointStore.
	doc2, _ := tx.OpenLiveDocument(docPath)
	gate2 := tx.NewHarnessGate(vault, nil)
	llm2 := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("已完成修改并落盘。", nil),
	}}
	h2, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, Model: llm2, Doc: doc2, Gate: gate2, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	resIter, err := h2.Runner.ResumeWithParams(ctx, "cp-rt-1", &adk.ResumeParams{
		Targets: map[string]any{toolIntID: &ApprovalDecision{Approved: true}},
	})
	if err != nil {
		t.Fatalf("ResumeWithParams: %v", err)
	}
	for {
		ev, ok := resIter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatalf("resume error: %v", ev.Err)
		}
	}
	if gate2.DiskWrites != 1 {
		t.Fatalf("expected 1 disk write via Intent WAL, got %d", gate2.DiskWrites)
	}
	got, _ := os.ReadFile(docPath)
	if !strings.Contains(string(got), "replicates: 4") {
		t.Fatalf("unexpected .asterml content:\n%s", string(got))
	}
}

func TestRuntime_EditRejected_And_Guards(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// 1. ModeLab shield blocks edit immediately.
	gate.ModeLab = true
	et := &EditTool{Doc: doc, Gate: gate}
	args := fmt.Sprintf(`{"uri":"vault://exp.asterml","expected_hash":%q,"idempotency_key":"idem-rt-2","ops":[{"TargetBlockID":"calc-1","Field":"replicates","Value":"9"}]}`, doc.DiskHash)
	if _, err := et.InvokableRun(ctx, args); !errors.Is(err, tx.ErrModeLabShield) {
		t.Fatalf("expected ErrModeLabShield, got %v", err)
	}
	gate.ModeLab = false

	// 2. Dirty LiveDocument blocks edit immediately.
	doc.EditUnsaved(sampleAsterML + "\n# unsaved\n")
	if _, err := et.InvokableRun(ctx, args); !errors.Is(err, tx.ErrUnsavedDraft) {
		t.Fatalf("expected ErrUnsavedDraft, got %v", err)
	}

	// 3. Reject path via ADK interrupt -> file untouched.
	docClean, _ := tx.OpenLiveDocument(docPath)
	llm := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "edit", Arguments: args}},
		}),
		schema.AssistantMessage("已取消。", nil),
	}}
	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, Model: llm, Doc: docClean, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	iter := h.Runner.Query(ctx, "edit replicates", adk.WithCheckPointID("cp-rt-reject"))
	var toolIntID string
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		if id := ExtractToolInterruptID(ev); id != "" {
			toolIntID = id
		}
	}
	resIter, err := h.Runner.ResumeWithParams(ctx, "cp-rt-reject", &adk.ResumeParams{
		Targets: map[string]any{toolIntID: &ApprovalDecision{Approved: false}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		ev, ok := resIter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
	}
	if gate.DiskWrites != 0 {
		t.Fatalf("expected 0 disk writes on reject, got %d", gate.DiskWrites)
	}
	got, _ := os.ReadFile(docPath)
	if !strings.Contains(string(got), "replicates: 3") {
		t.Fatalf("file mutated despite rejection:\n%s", string(got))
	}
}
