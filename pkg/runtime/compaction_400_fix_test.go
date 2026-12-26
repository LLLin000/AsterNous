package runtime

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"

	modelpkg "github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestReconstructMessages_SelfHealsOrphanedToolEntries(t *testing.T) {
	entries := []tx.SessionEntry{
		{Kind: "user", Role: "user", Content: "old turn before compaction"},
		{
			Kind: "assistant", Role: "assistant",
			ToolCalls: []tx.ToolCallRecord{{ID: "call-before-compact", Type: "function", Name: "read", Arguments: "{}"}},
		},
		{Kind: "tool", Role: "tool", ToolCallID: "call-before-compact", ToolName: "read", Content: "old result"},
		// Persisted compaction node followed by poisoned orphaned tool entries from old bug!
		{Kind: "compaction", Role: "system", Content: "Compacted summary of turn 1"},
		{Kind: "tool", Role: "tool", ToolCallID: "call-before-compact", ToolName: "read", Content: "orphaned tool 1"},
		{Kind: "tool", Role: "tool", ToolCallID: "call-never-existed", ToolName: "read", Content: "orphaned tool 2"},
		{Kind: "tool", Role: "tool", ToolCallID: "", ToolName: "read", Content: "empty call id"},
		// Legacy entry lacking Kind with orphaned tool
		{Role: "tool", ToolCallID: "call-legacy-orphan", ToolName: "read", Content: "legacy orphan"},
		// Valid post-compaction turn with matching assistant + tool
		{Kind: "user", Role: "user", Content: "continue assay"},
		{
			Kind: "assistant", Role: "assistant", Content: "reading now",
			ToolCalls: []tx.ToolCallRecord{{ID: "call-valid-after", Type: "function", Name: "read", Arguments: "{}"}},
		},
		{Kind: "tool", Role: "tool", ToolCallID: "call-valid-after", ToolName: "read", Content: "valid result"},
	}

	msgs := reconstructMessages(entries)
	// Expected: [system(compaction), user("continue assay"), assistant(call-valid-after), tool(call-valid-after)]
	if len(msgs) != 4 {
		t.Fatalf("expected 4 reconstructed messages after self-healing orphans, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != schema.System {
		t.Fatalf("msgs[0] expected system compaction, got %v", msgs[0].Role)
	}
	if msgs[1].Role != schema.User || msgs[1].Content != "continue assay" {
		t.Fatalf("msgs[1] expected user, got %+v", msgs[1])
	}
	if msgs[2].Role != schema.Assistant || len(msgs[2].ToolCalls) != 1 || msgs[2].ToolCalls[0].ID != "call-valid-after" {
		t.Fatalf("msgs[2] expected assistant with call-valid-after, got %+v", msgs[2])
	}
	if msgs[3].Role != schema.Tool || msgs[3].ToolCallID != "call-valid-after" || msgs[3].Content != "valid result" {
		t.Fatalf("msgs[3] expected valid tool result, got %+v", msgs[3])
	}
}

func TestRunLoop_NormalizesEmptyToolCallIDBeforePersist(t *testing.T) {
	vault := t.TempDir()
	tree, err := tx.OpenSessionTree(vault, "s-norm-id")
	if err != nil {
		t.Fatalf("OpenSessionTree: %v", err)
	}

	llm := &scriptedModel{steps: []*schema.Message{
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "", Type: "function", Function: schema.FunctionCall{Name: "echo", Arguments: `{"x":1}`}},
		}),
		schema.AssistantMessage("Done.", nil),
	}}

	out, err := runLoop(context.Background(), LoopConfig{
		Model: llm,
		Tools: []LoopTool{{
			Name:     "echo",
			Info:     &schema.ToolInfo{Name: "echo", Desc: "echo tool"},
			ReadOnly: true,
			Run:      func(_ context.Context, _, _ string) (string, error) { return "ok", nil },
		}},
		Tree:          tree,
		MaxIterations: 4,
	}, []*schema.Message{schema.UserMessage("run echo")}, nil, nil, time.Now())
	if err != nil {
		t.Fatalf("runLoop: %v", err)
	}
	if !strings.Contains(out.Text, "Done.") {
		t.Fatalf("unexpected out.Text: %q", out.Text)
	}

	lineage, err := tree.Lineage(tree.ActiveLeaf())
	if err != nil {
		t.Fatalf("Lineage: %v", err)
	}
	var asstID, toolID string
	for _, e := range lineage {
		if e.Kind == "assistant" && len(e.ToolCalls) == 1 {
			asstID = e.ToolCalls[0].ID
		}
		if e.Kind == "tool" {
			toolID = e.ToolCallID
		}
	}
	if asstID == "" || toolID == "" || asstID != toolID {
		t.Fatalf("expected matching non-empty normalized call IDs in SessionTree, got assistant=%q tool=%q", asstID, toolID)
	}

	// Reconstructing must keep the normalized tool result intact!
	reconstructed := reconstructMessages(lineage)
	foundTool := false
	for _, m := range reconstructed {
		if m.Role == schema.Tool && m.ToolCallID == asstID {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("expected reconstructed messages to preserve normalized tool output %q, got %+v", asstID, reconstructed)
	}
}

func TestResolveModelProfileBudgets_LargeContextNoPrematureCompaction(t *testing.T) {
	cases := []struct {
		name string
		prof *modelpkg.ModelProfile
		want int
	}{
		{
			name: "1M+ context (muse-ember-1.1)",
			prof: &modelpkg.ModelProfile{Name: "muse-ember-1.1", ContextWindow: 1048576},
			want: 200,
		},
		{
			name: "1M context (deepseek-v4.1-flash)",
			prof: &modelpkg.ModelProfile{Name: "deepseek-v4.1-flash", ContextWindow: 1000000},
			want: 200,
		},
		{
			name: "400k context (gpt-5)",
			prof: &modelpkg.ModelProfile{Name: "gpt-5", ContextWindow: 400000},
			want: 120,
		},
		{
			name: "200k context (claude-sonnet-4-5)",
			prof: &modelpkg.ModelProfile{Name: "claude-sonnet-4-5", ContextWindow: 200000},
			want: 120,
		},
		{
			name: "128k context (deepseek-chat)",
			prof: &modelpkg.ModelProfile{Name: "deepseek-chat", ContextWindow: 128000},
			want: 60,
		},
		{
			name: "nil profile fallback",
			prof: nil,
			want: 60,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, got := resolveModelProfileBudgets(HarnessConfig{ModelProfile: tc.prof})
			if got != tc.want {
				t.Fatalf("resolveModelProfileBudgets(%s) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}
}

func TestRunLoop_CostFallbackAndAPICostPrecedence(t *testing.T) {
	// 1. No API cost_usd for claude-sonnet-4-5 -> EstimateCostUSD fallback populates CostUSD (both stream & non-stream).
	for _, enableStream := range []bool{false, true} {
		msg := schema.AssistantMessage("ok", nil)
		msg.ResponseMeta = &schema.ResponseMeta{
			FinishReason: "stop",
			Usage: &schema.TokenUsage{
				PromptTokens:       1_000_000,
				CompletionTokens:   100_000,
				TotalTokens:        1_100_000,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 400_000},
			},
		}
		out, err := runLoop(context.Background(), LoopConfig{
			Model:           &scriptedModel{steps: []*schema.Message{msg}},
			EnableStreaming: enableStream,
			ModelProfile:    &modelpkg.ModelProfile{Name: "claude-sonnet-4-5", ContextWindow: 200000},
			MaxIterations:   2,
		}, []*schema.Message{schema.UserMessage("hi")}, nil, nil, time.Now())
		if err != nil {
			t.Fatalf("runLoop(stream=%v): %v", enableStream, err)
		}
		if math.Abs(out.CostUSD-3.42) > 1e-9 {
			t.Fatalf("stream=%v expected fallback CostUSD=3.42, got %v", enableStream, out.CostUSD)
		}
	}

	// 2. Explicit API cost_usd takes precedence over fallback.
	msgWithAPI := schema.AssistantMessage("ok", nil)
	msgWithAPI.ResponseMeta = &schema.ResponseMeta{
		FinishReason: "stop",
		Usage:        &schema.TokenUsage{PromptTokens: 1_000_000, CompletionTokens: 100_000, TotalTokens: 1_100_000},
	}
	msgWithAPI.Extra = map[string]any{"cost_usd": 0.0123, "resolved_model": "claude-sonnet-4-5"}
	outAPI, err := runLoop(context.Background(), LoopConfig{
		Model:           &scriptedModel{steps: []*schema.Message{msgWithAPI}},
		EnableStreaming: true,
		ModelProfile:    &modelpkg.ModelProfile{Name: "claude-sonnet-4-5", ContextWindow: 200000},
		MaxIterations:   2,
	}, []*schema.Message{schema.UserMessage("hi")}, nil, nil, time.Now())
	if err != nil {
		t.Fatalf("runLoop api cost: %v", err)
	}
	if math.Abs(outAPI.CostUSD-0.0123) > 1e-9 {
		t.Fatalf("expected API cost_usd=0.0123 to take precedence, got %v", outAPI.CostUSD)
	}

	// 3. Subscription-included model (muse-ember-1.1) without API cost stays 0.
	msgSub := schema.AssistantMessage("ok", nil)
	msgSub.ResponseMeta = &schema.ResponseMeta{
		FinishReason: "stop",
		Usage:        &schema.TokenUsage{PromptTokens: 50000, CompletionTokens: 2000, TotalTokens: 52000},
	}
	outSub, err := runLoop(context.Background(), LoopConfig{
		Model:           &scriptedModel{steps: []*schema.Message{msgSub}},
		EnableStreaming: true,
		ModelProfile:    &modelpkg.ModelProfile{Name: "muse-ember-1.1", ContextWindow: 1048576},
		MaxIterations:   2,
	}, []*schema.Message{schema.UserMessage("hi")}, nil, nil, time.Now())
	if err != nil {
		t.Fatalf("runLoop sub model: %v", err)
	}
	if outSub.CostUSD != 0 {
		t.Fatalf("expected subscription-included muse-ember-1.1 CostUSD=0 when API omits cost, got %v", outSub.CostUSD)
	}
}
