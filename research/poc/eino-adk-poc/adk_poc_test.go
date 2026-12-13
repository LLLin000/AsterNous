package einoadkpoc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type editPromptInfo struct {
	Op       string
	TargetID string
	Field    string
	Value    string
}

type editState struct {
	TargetID string
	Field    string
	Value    string
}

type approvalDecision struct {
	Approved bool
}

func init() {
	schema.Register[*editPromptInfo]()
	schema.Register[*editState]()
	schema.Register[*approvalDecision]()
}

// diskCheckPointStore persists Eino ADK checkpoints to disk across Runner restarts.
type diskCheckPointStore struct {
	dir string
}

func (s *diskCheckPointStore) Get(_ context.Context, id string) ([]byte, bool, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, id+".chk"))
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (s *diskCheckPointStore) Set(_ context.Context, id string, data []byte) error {
	return os.WriteFile(filepath.Join(s.dir, id+".chk"), data, 0o644)
}

// scriptedModel implements model.ToolCallingChatModel with zero external SDKs.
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

// --- 4 Orthogonal Primitives: read / edit / calc / viz ---

type readTool struct {
	docPath string
	runs    atomic.Int32
}

func (t *readTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "read",
		Desc: "Unified read over source://, asterml://, vault://",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri": {Type: schema.String, Required: true},
		}),
	}, nil
}

func (t *readTool) InvokableRun(_ context.Context, _ string, _ ...tool.Option) (string, error) {
	t.runs.Add(1)
	b, err := os.ReadFile(t.docPath)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type calcTool struct{ runs atomic.Int32 }

func (t *calcTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "calc",
		Desc: "Deterministic Quantity-Aware scientific expression evaluator",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"expr": {Type: schema.String, Required: true},
		}),
	}, nil
}

func (t *calcTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	t.runs.Add(1)
	return `{"result":"1.44 mL","input":"` + argsJSON + `"}`, nil
}

type vizTool struct{ runs atomic.Int32 }

func (t *vizTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "viz",
		Desc: "Declarative AsterViz v2 canvas compose/patch/compile_to",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"action": {Type: schema.String, Required: true},
		}),
	}, nil
}

func (t *vizTool) InvokableRun(_ context.Context, _ string, _ ...tool.Option) (string, error) {
	t.runs.Add(1)
	return `{"scene_id":"dose-plan","total_prep":"1.44 mL"}`, nil
}

// editTool is wrapped by Harness Gate semantics (tool.StatefulInterrupt).
type editTool struct {
	docPath string
	runs    atomic.Int32
}

func (t *editTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "edit",
		Desc: "Surgical edit on .asterml (hashline + stable block ID)",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"target_id": {Type: schema.String, Required: true},
			"field":     {Type: schema.String, Required: true},
			"value":     {Type: schema.String, Required: true},
		}),
	}, nil
}

func (t *editTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	wasInterrupted, hasState, st := tool.GetInterruptState[*editState](ctx)
	if !wasInterrupted {
		var req struct {
			TargetID string `json:"target_id"`
			Field    string `json:"field"`
			Value    string `json:"value"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", err
		}
		return "", tool.StatefulInterrupt(ctx,
			&editPromptInfo{Op: "edit", TargetID: req.TargetID, Field: req.Field, Value: req.Value},
			&editState{TargetID: req.TargetID, Field: req.Field, Value: req.Value},
		)
	}
	if !hasState {
		return "", fmt.Errorf("missing edit interrupt state")
	}
	isResume, hasData, ans := tool.GetResumeContext[*approvalDecision](ctx)
	if !isResume || !hasData || !ans.Approved {
		return "edit_rejected_by_user", nil
	}
	t.runs.Add(1)
	if err := os.WriteFile(t.docPath, []byte(fmt.Sprintf("%s: %s\n", st.Field, st.Value)), 0o644); err != nil {
		return "", err
	}
	return "edit_committed", nil
}

func buildSciAgentAndRunner(t *testing.T, cp adk.CheckPointStore, llm *scriptedModel, rt *readTool, ct *calcTool, vt *vizTool, et *editTool) *adk.Runner {
	t.Helper()
	ctx := context.Background()
	agent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name:        "asterlab-sci-agent",
		Description: "Scientific Design Harness",
		Instruction: "Use read, calc, viz, edit.",
		Model:       llm,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: []tool.BaseTool{rt, ct, vt, et},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewChatModelAgent: %v", err)
	}
	return adk.NewRunner(ctx, adk.RunnerConfig{
		Agent:           agent,
		CheckPointStore: cp,
	})
}

func extractToolInterruptID(ev *adk.AgentEvent) string {
	if ev == nil || ev.Action == nil || ev.Action.Interrupted == nil || len(ev.Action.Interrupted.InterruptContexts) == 0 {
		return ""
	}
	c := ev.Action.Interrupted.InterruptContexts[0]
	for c != nil {
		if len(c.Address) > 0 && c.Address[len(c.Address)-1].Type == adk.AddressSegmentTool {
			return c.ID
		}
		c = c.Parent
	}
	return ""
}

func TestEinoADK_FourPrimitives_ApproveAndResumeFromDisk(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp := &diskCheckPointStore{dir: dir}
	rt := &readTool{docPath: docPath}
	ct := &calcTool{}
	vt := &vizTool{}
	et := &editTool{docPath: docPath}

	llm1 := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current/raw"}`}},
			{ID: "tc2", Function: schema.FunctionCall{Name: "calc", Arguments: `{"expr":"4*3*100 uL*1.2"}`}},
			{ID: "tc3", Function: schema.FunctionCall{Name: "viz", Arguments: `{"action":"compose"}`}},
		}),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc4", Function: schema.FunctionCall{Name: "edit", Arguments: `{"target_id":"calc-1","field":"replicates","value":"4"}`}},
		}),
	}}

	ctx := context.Background()
	r1 := buildSciAgentAndRunner(t, cp, llm1, rt, ct, vt, et)
	iter := r1.Query(ctx, "plan 4 replicates and update asterml", adk.WithCheckPointID("cp-sci-1"))

	var interruptToolID string
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatalf("unexpected error: %v", ev.Err)
		}
		if id := extractToolInterruptID(ev); id != "" {
			interruptToolID = id
		}
	}
	if interruptToolID == "" {
		t.Fatal("expected edit tool to trigger StatefulInterrupt")
	}
	if rt.runs.Load() != 1 || ct.runs.Load() != 1 || vt.runs.Load() != 1 {
		t.Fatalf("expected read/calc/viz to auto-run once each, got read=%d calc=%d viz=%d", rt.runs.Load(), ct.runs.Load(), vt.runs.Load())
	}
	if et.runs.Load() != 0 {
		t.Fatalf("edit must not execute before approval")
	}

	// Simulate restart: brand-new Runner + fresh scriptedModel over the same disk CheckPointStore.
	llm2 := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("已确认并将 replicates 更新为 4。", nil),
	}}
	r2 := buildSciAgentAndRunner(t, cp, llm2, rt, ct, vt, et)
	resumeIter, err := r2.ResumeWithParams(ctx, "cp-sci-1", &adk.ResumeParams{
		Targets: map[string]any{
			interruptToolID: &approvalDecision{Approved: true},
		},
	})
	if err != nil {
		t.Fatalf("ResumeWithParams: %v", err)
	}
	var lastText string
	for {
		ev, ok := resumeIter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatalf("resume error: %v", ev.Err)
		}
		if ev.Output != nil && ev.Output.MessageOutput != nil && ev.Output.MessageOutput.Message != nil {
			lastText = ev.Output.MessageOutput.Message.Content
		}
	}
	if et.runs.Load() != 1 {
		t.Fatalf("expected edit to execute once after approval, got %d", et.runs.Load())
	}
	gotBytes, _ := os.ReadFile(docPath)
	if string(gotBytes) != "replicates: 4\n" {
		t.Fatalf("unexpected file content: %q", string(gotBytes))
	}
	t.Logf("ADK final response: %s", lastText)
}

func TestEinoADK_EditRejected_FileUntouched(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp := &diskCheckPointStore{dir: dir}
	rt := &readTool{docPath: docPath}
	ct := &calcTool{}
	vt := &vizTool{}
	et := &editTool{docPath: docPath}

	llm := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "edit", Arguments: `{"target_id":"calc-1","field":"replicates","value":"99"}`}},
		}),
		schema.AssistantMessage("已取消修改。", nil),
	}}

	ctx := context.Background()
	runner := buildSciAgentAndRunner(t, cp, llm, rt, ct, vt, et)
	iter := runner.Query(ctx, "change replicates to 99", adk.WithCheckPointID("cp-sci-reject"))
	var interruptToolID string
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		if id := extractToolInterruptID(ev); id != "" {
			interruptToolID = id
		}
	}
	if interruptToolID == "" {
		t.Fatal("expected edit interrupt")
	}

	resumeIter, err := runner.ResumeWithParams(ctx, "cp-sci-reject", &adk.ResumeParams{
		Targets: map[string]any{
			interruptToolID: &approvalDecision{Approved: false},
		},
	})
	if err != nil {
		t.Fatalf("ResumeWithParams: %v", err)
	}
	for {
		ev, ok := resumeIter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
	}
	if et.runs.Load() != 0 {
		t.Fatalf("edit executed despite rejection!")
	}
	gotBytes, _ := os.ReadFile(docPath)
	if string(gotBytes) != "replicates: 3\n" {
		t.Fatalf("file mutated despite rejection: %q", string(gotBytes))
	}
}
