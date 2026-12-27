package model

import (
	"context"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestOpenAIResponsesInput_FiltersUnpairedCallsAndOutputs(t *testing.T) {
	input := []*schema.Message{
		schema.SystemMessage("System instructions"),
		// Orphaned leading tool output (e.g. from poisoned compaction history)
		{Role: schema.Tool, ToolCallID: "call_orphan_lead", ToolName: "read", Content: "should drop"},
		// Out-of-order tool output appearing before its assistant call
		{Role: schema.Tool, ToolCallID: "call_too_early", ToolName: "read", Content: "too early"},
		schema.UserMessage("Check experiment"),
		// Assistant with one valid paired call, one unmatched call (cancelled/rewound), and one empty ID
		{
			Role:    schema.Assistant,
			Content: "Inspecting resources.",
			ToolCalls: []schema.ToolCall{
				{ID: "call_valid_1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.md"}`}},
				{ID: "call_unmatched", Type: "function", Function: schema.FunctionCall{Name: "edit", Arguments: `{}`}},
				{ID: "", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{}`}},
				{ID: "call_valid_2", Type: "function", Function: schema.FunctionCall{Name: "calc", Arguments: ""}},
			},
		},
		{Role: schema.Tool, ToolCallID: "call_valid_1", ToolName: "read", Content: "doc ok"},
		// Duplicate tool output for call_valid_1 should also be skipped
		{Role: schema.Tool, ToolCallID: "call_valid_1", ToolName: "read", Content: "duplicate"},
		{Role: schema.Tool, ToolCallID: "call_valid_2", ToolName: "calc", Content: "calc ok"},
		// Orphaned trailing tool output with unknown ID
		{Role: schema.Tool, ToolCallID: "call_unknown", ToolName: "read", Content: "drop me"},
		// Assistant with call whose output appeared BEFORE it (invalid order -> never paired)
		{
			Role: schema.Assistant,
			ToolCalls: []schema.ToolCall{
				{ID: "call_too_early", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{}`}},
			},
		},
	}

	items, instructions, err := openAIResponsesInput(input)
	if err != nil {
		t.Fatalf("openAIResponsesInput error: %v", err)
	}
	if instructions != "System instructions" {
		t.Fatalf("unexpected instructions: %q", instructions)
	}

	// Verify exact emitted items:
	// 1. user("Check experiment")
	// 2. assistant("Inspecting resources.")
	// 3. function_call(call_valid_1)
	// 4. function_call(call_valid_2)
	// 5. function_call_output(call_valid_1)
	// 6. function_call_output(call_valid_2)
	if len(items) != 6 {
		t.Fatalf("expected 6 valid paired items, got %d: %#v", len(items), items)
	}

	seenCalls := map[string]bool{}
	seenOutputs := map[string]bool{}
	for idx, raw := range items {
		m, _ := raw.(map[string]any)
		typ, _ := m["type"].(string)
		switch typ {
		case "function_call":
			cid, _ := m["call_id"].(string)
			if cid != "call_valid_1" && cid != "call_valid_2" {
				t.Fatalf("item[%d] emitted unexpected function_call %q", idx, cid)
			}
			if seenCalls[cid] {
				t.Fatalf("duplicate function_call %q", cid)
			}
			seenCalls[cid] = true
		case "function_call_output":
			cid, _ := m["call_id"].(string)
			if !seenCalls[cid] {
				t.Fatalf("item[%d] emitted function_call_output %q before its function_call", idx, cid)
			}
			if seenOutputs[cid] {
				t.Fatalf("duplicate function_call_output %q", cid)
			}
			seenOutputs[cid] = true
		}
	}
	if len(seenCalls) != 2 || len(seenOutputs) != 2 {
		t.Fatalf("expected 2 paired call/output pairs, got calls=%v outputs=%v", seenCalls, seenOutputs)
	}
}

func TestOpenAIResponses_UsageCostParsing_StreamAndNonStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if len(body) > 0 && containsStreamTrue(string(body)) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
			_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"muse-ember-1.1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":1000,\"output_tokens\":250,\"total_tokens\":1250,\"input_tokens_details\":{\"cached_tokens\":400},\"cost\":0.00456}}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"muse-ember-1.1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":2000,"output_tokens":500,"total_tokens":2500,"input_tokens_details":{"cached_tokens":800},"cost":0.00912}}`)
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{
		Dialect: DialectOpenAIResponses,
		BaseURL: srv.URL + "/v1",
		APIKey:  "test-key",
		Model:   "muse-ember-1.1",
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}

	// Non-streaming Generate
	msg, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	gotCost, _ := msg.Extra["cost_usd"].(float64)
	if math.Abs(gotCost-0.00912) > 1e-9 {
		t.Fatalf("Generate cost_usd = %v, want 0.00912 (extra=%#v)", gotCost, msg.Extra)
	}

	// Streaming Stream
	sr, err := a.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer sr.Close()
	var streamCost float64
	for {
		ch, rerr := sr.Recv()
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			t.Fatalf("Stream Recv: %v", rerr)
		}
		if ch != nil && ch.Extra != nil {
			if c, ok := ch.Extra["cost_usd"].(float64); ok && c > 0 {
				streamCost = c
			}
		}
	}
	if math.Abs(streamCost-0.00456) > 1e-9 {
		t.Fatalf("Stream cost_usd = %v, want 0.00456", streamCost)
	}
}

func containsStreamTrue(s string) bool {
	for i := 0; i+13 <= len(s); i++ {
		if s[i:i+13] == `"stream":true` {
			return true
		}
	}
	return false
}

func TestEstimateCostUSD(t *testing.T) {
	// Claude 4.5 Sonnet: $3.00/1M input, $0.30/1M cached, $15.00/1M output
	// 1,000,000 input (400,000 cached, 600,000 uncached) + 100,000 output
	// = 0.6*3.00 + 0.4*0.30 + 0.1*15.00 = 1.80 + 0.12 + 1.50 = 3.42
	got := EstimateCostUSD("claude-sonnet-4-5", 1_000_000, 400_000, 100_000)
	if math.Abs(got-3.42) > 1e-9 {
		t.Fatalf("claude-sonnet-4-5 EstimateCostUSD = %v, want 3.42", got)
	}

	// Dated snapshot suffix resolves to claude-sonnet-4-5
	gotDated := EstimateCostUSD("claude-sonnet-4-5-20250929", 1_000_000, 400_000, 100_000)
	if math.Abs(gotDated-3.42) > 1e-9 {
		t.Fatalf("dated claude-sonnet-4-5 EstimateCostUSD = %v, want 3.42", gotDated)
	}

	// Provider-prefixed OpenRouter ID
	gotOR := EstimateCostUSD("anthropic/claude-sonnet-4-5", 1_000_000, 400_000, 100_000)
	if math.Abs(gotOR-3.42) > 1e-9 {
		t.Fatalf("openrouter claude-sonnet-4-5 EstimateCostUSD = %v, want 3.42", gotOR)
	}

	// DeepSeek V3: $0.27/1M in, $0.07/1M cached, $1.10/1M out
	gotDS := EstimateCostUSD("deepseek-chat", 1_000_000, 500_000, 1_000_000)
	wantDS := 0.5*0.27 + 0.5*0.07 + 1.0*1.10
	if math.Abs(gotDS-wantDS) > 1e-9 {
		t.Fatalf("deepseek-chat EstimateCostUSD = %v, want %v", gotDS, wantDS)
	}

	// Subscription-included & local models must return 0 when API omits cost
	for _, id := range []string{"muse-ember-1.1", "deepseek-v4.1-flash", "qwen2.5:14b", "unknown-custom-model"} {
		if c := EstimateCostUSD(id, 500_000, 100_000, 50_000); c != 0 {
			t.Fatalf("expected 0 fallback cost for %q, got %v", id, c)
		}
	}
}

func TestOpenAIResponses_UsageAliasesAndDoneEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"结果正常\"}\n\n")
		_, _ = io.WriteString(w, "event: response.done\ndata: {\"type\":\"response.done\",\"usage\":{\"prompt_tokens\":3200,\"completion_tokens\":480,\"prompt_tokens_details\":{\"cached_tokens\":600}}}\n\n")
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{
		Dialect: DialectOpenAIResponses,
		BaseURL: srv.URL + "/v1",
		APIKey:  "test-key",
		Model:   "muse-ember-1.1",
	})
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	sr, err := a.Stream(context.Background(), []*schema.Message{schema.UserMessage("分析数据")})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer sr.Close()
	var gotIn, gotOut, gotCached int
	for {
		ch, rerr := sr.Recv()
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			t.Fatalf("Recv: %v", rerr)
		}
		if ch != nil && ch.ResponseMeta != nil && ch.ResponseMeta.Usage != nil {
			gotIn = ch.ResponseMeta.Usage.PromptTokens
			gotOut = ch.ResponseMeta.Usage.CompletionTokens
			gotCached = ch.ResponseMeta.Usage.PromptTokenDetails.CachedTokens
		}
	}
	if gotIn != 3200 || gotOut != 480 || gotCached != 600 {
		t.Fatalf("expected response.done prompt/completion/cached = 3200/480/600, got %d/%d/%d", gotIn, gotOut, gotCached)
	}
}
