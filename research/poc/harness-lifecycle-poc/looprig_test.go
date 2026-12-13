package lifecyclepoc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/looprig/core/content"
	"github.com/looprig/core/uuid"
	"github.com/looprig/harness/pkg/event"
	"github.com/looprig/harness/pkg/gate"
	"github.com/looprig/harness/pkg/loop"
	"github.com/looprig/harness/pkg/rig"
	"github.com/looprig/harness/pkg/session"
	"github.com/looprig/harness/pkg/sessionstore"
	"github.com/looprig/harness/pkg/tool"
	"github.com/looprig/inference"
	model "github.com/looprig/inference/model"
	stream "github.com/looprig/inference/stream"
	"github.com/looprig/storage"
	"github.com/looprig/storage/memstore"
)

type scriptedStep struct {
	chunks []content.Chunk
}

type scriptedLLM struct {
	mu    sync.Mutex
	calls int
	steps []scriptedStep
}

func (*scriptedLLM) Invoke(context.Context, inference.Request) (*inference.Response, error) {
	return nil, errors.New("Invoke unused")
}

func (l *scriptedLLM) Stream(context.Context, inference.Request) (*stream.StreamReader[content.Chunk], error) {
	l.mu.Lock()
	idx := l.calls
	l.calls++
	l.mu.Unlock()
	var chunks []content.Chunk
	if idx < len(l.steps) {
		chunks = l.steps[idx].chunks
	} else {
		chunks = []content.Chunk{&content.TextChunk{Text: "done"}}
	}
	pos := 0
	return stream.NewStreamReader(func() (content.Chunk, error) {
		if pos == len(chunks) {
			return nil, io.EOF
		}
		c := chunks[pos]
		pos++
		return c, nil
	}, nil), nil
}

type sciAccessSource struct{}

func (sciAccessSource) AccessVersion() uint16 { return gate.CurrentAccessVersion }
func (sciAccessSource) AccessFor(_ string, match string) (uint8, error) {
	if match == "edit" {
		return gate.AccessGated, nil
	}
	return gate.AccessAllow, nil
}

type noopRuleWriter struct{}

func (noopRuleWriter) WriteRules(context.Context, []tool.RuleCandidate) error { return nil }

type readTool struct {
	path string
	runs atomic.Int32
	big  bool
}

func (*readTool) Info(context.Context) (*tool.ToolInfo, error) {
	return &tool.ToolInfo{Name: "read", Schema: json.RawMessage(`{"type":"object"}`)}, nil
}

func (*readTool) PrepareCall(_ context.Context, _ uuid.UUID, _ string) (tool.Request, tool.PreparedArtifact, error) {
	return tool.Request{
		ToolName: "read",
		Summary:  "read asterml",
		Requirements: []tool.Requirement{{
			Kind: "tool.invoke", Scope: "read", Match: "read", Description: "read document",
		}},
	}, nil, nil
}

func (t *readTool) InvokableRun(context.Context, string) (*tool.ToolResult, error) {
	t.runs.Add(1)
	if t.big {
		return tool.TextResult(strings.Repeat("STEP_ROW_", 5000)), nil
	}
	b, err := os.ReadFile(t.path)
	if err != nil {
		return nil, err
	}
	return tool.TextResult(string(b)), nil
}

type editTool struct {
	path    string
	content string
	runs    atomic.Int32
}

func (*editTool) Info(context.Context) (*tool.ToolInfo, error) {
	return &tool.ToolInfo{Name: "edit", Schema: json.RawMessage(`{"type":"object"}`)}, nil
}

func (*editTool) PrepareCall(_ context.Context, _ uuid.UUID, _ string) (tool.Request, tool.PreparedArtifact, error) {
	return tool.Request{
		ToolName: "edit",
		Summary:  "apply surgical edit to asterml",
		Requirements: []tool.Requirement{{
			Kind: "tool.invoke", Scope: "edit", Match: "edit", Description: "edit document",
		}},
	}, nil, nil
}

func (t *editTool) InvokableRun(context.Context, string) (*tool.ToolResult, error) {
	t.runs.Add(1)
	if err := os.WriteFile(t.path, []byte(t.content), 0o644); err != nil {
		return nil, err
	}
	return tool.TextResult("edit_committed"), nil
}

func newTestStore(t *testing.T) *sessionstore.Store {
	t.Helper()
	backend := memstore.New()
	composite, err := storage.NewCompositeWithOrderedIndex(backend.Ledger, backend.Leaser, backend.KV, backend.Blobs, backend.OrderedIndex)
	if err != nil {
		t.Fatalf("NewCompositeWithOrderedIndex: %v", err)
	}
	st, err := sessionstore.Open(composite)
	if err != nil {
		t.Fatalf("sessionstore.Open: %v", err)
	}
	return st
}

func buildLooprig(t *testing.T, st *sessionstore.Store, llm inference.Client, rt *readTool, et *editTool) *rig.Rig {
	t.Helper()
	ev, err := gate.NewInteractiveEvaluator(
		[]gate.AccessBinding{{Kind: "tool.invoke", Source: sciAccessSource{}}},
		nil,
		loop.GateApprover(),
		noopRuleWriter{},
		nil,
	)
	if err != nil {
		t.Fatalf("NewInteractiveEvaluator: %v", err)
	}
	def, err := loop.Define(
		loop.WithName("sci-agent"),
		loop.WithInference(llm, model.Model{
			Provider: "mock", APIFormat: model.APIFormatOpenAI, BaseURL: "http://localhost", Name: "mock-sci",
		}),
		loop.WithTools(
			tool.NewDefinition("read", 0, func(context.Context, tool.Bindings) ([]tool.InvokableTool, error) {
				return []tool.InvokableTool{rt}, nil
			}),
			tool.NewDefinition("edit", 0, func(context.Context, tool.Bindings) ([]tool.InvokableTool, error) {
				return []tool.InvokableTool{et}, nil
			}),
		),
		loop.WithAccessGate(ev),
		loop.WithPolicyRevision("sci-v1"),
	)
	if err != nil {
		t.Fatalf("loop.Define: %v", err)
	}
	r, err := rig.Define(
		rig.WithLoops(def),
		rig.WithPrimers("sci-agent"),
		rig.WithSessionStore(st),
	)
	if err != nil {
		t.Fatalf("rig.Define: %v", err)
	}
	return r
}

func runTurnAndHandleGates(t *testing.T, ctx context.Context, ctrl session.SessionController, prompt string, action gate.ApprovalAction) (gateCount int) {
	t.Helper()
	sub, err := ctrl.SubscribeEvents(event.EventFilter{Enduring: event.LoopScope{All: true}})
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	defer sub.Close()

	if _, err := ctrl.Submit(ctx, []content.Block{&content.TextBlock{Text: prompt}}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	for {
		select {
		case delivery := <-sub.Events():
			if _, ok := delivery.Event.(event.PermissionRequested); ok {
				lister := ctrl.(interface{ ListGates(context.Context) []gate.Gate })
				open := lister.ListGates(ctx)
				if len(open) != 1 {
					t.Fatalf("got %d open gates, want 1", len(open))
				}
				gateCount++
				if err := ctrl.RespondGate(ctx, gate.GateResponse{
					GateID: open[0].ID,
					Action: string(action),
					Source: gate.ResponseSource{Kind: gate.ResponseFromUser},
				}); err != nil {
					t.Fatalf("RespondGate: %v", err)
				}
			}
			if delivery.Event.EndsTurn() {
				return gateCount
			}
		case <-ctx.Done():
			t.Fatalf("timeout waiting for turn end: %v", ctx.Err())
		}
	}
}

func TestLooprig_ReadAutoAllowed_EditApprovedAndRestored(t *testing.T) {
	docPath := filepath.Join(t.TempDir(), "exp.asterml")
	if err := os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := newTestStore(t)
	rt := &readTool{path: docPath}
	et := &editTool{path: docPath, content: "replicates: 4\n"}
	llm := &scriptedLLM{steps: []scriptedStep{
		{chunks: []content.Chunk{&content.ToolUseChunk{Index: 0, ID: "c1", Name: "read", InputJSON: `{}`}}},
		{chunks: []content.Chunk{&content.ToolUseChunk{Index: 0, ID: "c2", Name: "edit", InputJSON: `{}`}}},
		{chunks: []content.Chunk{&content.TextChunk{Text: "updated to 4 replicates"}}},
	}}

	r1 := buildLooprig(t, st, llm, rt, et)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	s1, err := r1.NewSession(ctx)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	sid := s1.SessionID()

	gates := runTurnAndHandleGates(t, ctx, s1, "increase replicates to 4", gate.ApprovalApprove)
	if gates != 1 {
		t.Fatalf("expected 1 gate (only for edit, read auto-allowed), got %d", gates)
	}
	if rt.runs.Load() != 1 || et.runs.Load() != 1 {
		t.Fatalf("unexpected tool runs: read=%d edit=%d", rt.runs.Load(), et.runs.Load())
	}
	gotBytes, _ := os.ReadFile(docPath)
	if string(gotBytes) != "replicates: 4\n" {
		t.Fatalf("unexpected file content: %q", string(gotBytes))
	}
	if err := s1.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// Simulated restart: new rig + new LLM over the same session store.
	rt2 := &readTool{path: docPath}
	et2 := &editTool{path: docPath, content: "should_not_run"}
	llm2 := &scriptedLLM{steps: []scriptedStep{
		{chunks: []content.Chunk{&content.TextChunk{Text: "resumed ok"}}},
	}}
	r2 := buildLooprig(t, st, llm2, rt2, et2)
	s2, err := r2.RestoreSession(ctx, sid)
	if err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	defer func() { _ = s2.Shutdown(context.Background()) }()

	gates2 := runTurnAndHandleGates(t, ctx, s2, "confirm status", gate.ApprovalApprove)
	if gates2 != 0 {
		t.Fatalf("expected 0 gates on follow-up turn, got %d", gates2)
	}
	if et2.runs.Load() != 0 {
		t.Fatalf("historical edit re-executed during restore! runs=%d", et2.runs.Load())
	}
}

func TestLooprig_EditRejectedByGate(t *testing.T) {
	docPath := filepath.Join(t.TempDir(), "exp.asterml")
	if err := os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := newTestStore(t)
	rt := &readTool{path: docPath}
	et := &editTool{path: docPath, content: "replicates: 99\n"}
	llm := &scriptedLLM{steps: []scriptedStep{
		{chunks: []content.Chunk{&content.ToolUseChunk{Index: 0, ID: "c1", Name: "edit", InputJSON: `{}`}}},
		{chunks: []content.Chunk{&content.TextChunk{Text: "edit declined by user"}}},
	}}

	r := buildLooprig(t, st, llm, rt, et)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := r.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Shutdown(context.Background()) }()

	gates := runTurnAndHandleGates(t, ctx, s, "change replicates", gate.ApprovalDeny)
	if gates != 1 {
		t.Fatalf("expected 1 gate, got %d", gates)
	}
	if et.runs.Load() != 0 {
		t.Fatalf("edit tool executed despite rejection! runs=%d", et.runs.Load())
	}
	gotBytes, _ := os.ReadFile(docPath)
	if string(gotBytes) != "replicates: 3\n" {
		t.Fatalf("file mutated despite rejection: %q", string(gotBytes))
	}
}

func TestLooprig_LargeToolOutputConstants(t *testing.T) {
	// Verify looprig exposes built-in tool output materialization primitives.
	if loop.ReadToolResultToolName != "read_tool_result" {
		t.Fatalf("unexpected ReadToolResultToolName: %q", loop.ReadToolResultToolName)
	}
	if loop.DefaultMaterializedToolResultBytes <= 0 {
		t.Fatalf("unexpected DefaultMaterializedToolResultBytes: %d", loop.DefaultMaterializedToolResultBytes)
	}
	t.Logf("looprig built-in spillover: tool=%s threshold=%d bytes",
		loop.ReadToolResultToolName, loop.DefaultMaterializedToolResultBytes)
}
