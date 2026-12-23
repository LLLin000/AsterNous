package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestRepairToolArgsJSON(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantRepair bool
		checkKey   string
		checkVal   any
	}{
		{
			name:       "valid_unchanged",
			raw:        `{"uri":"asterml://current/outline"}`,
			wantRepair: false,
			checkKey:   "uri",
			checkVal:   "asterml://current/outline",
		},
		{
			name:       "empty_becomes_object",
			raw:        "   ",
			wantRepair: true,
		},
		{
			name:       "markdown_fence",
			raw:        "```json\n{\"mode\":\"ratio_dilution\"}\n```",
			wantRepair: true,
			checkKey:   "mode",
			checkVal:   "ratio_dilution",
		},
		{
			name:       "unquoted_keys_and_trailing_comma",
			raw:        `{uri: "obj://plate-1", top_k: 3,}`,
			wantRepair: true,
			checkKey:   "uri",
			checkVal:   "obj://plate-1",
		},
		{
			name:       "unclosed_brace_and_string",
			raw:        `{"query":"cell seeding`,
			wantRepair: true,
			checkKey:   "query",
			checkVal:   "cell seeding",
		},
		{
			name:       "smart_quotes",
			raw:        `{“uri”: “scene://s1”}`,
			wantRepair: true,
			checkKey:   "uri",
			checkVal:   "scene://s1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, repaired := RepairToolArgsJSON(tc.raw)
			if repaired != tc.wantRepair {
				t.Fatalf("repaired=%v want=%v got=%q", repaired, tc.wantRepair, got)
			}
			if !json.Valid([]byte(got)) {
				t.Fatalf("expected valid JSON output, got %q", got)
			}
			if tc.checkKey != "" {
				var m map[string]any
				if err := json.Unmarshal([]byte(got), &m); err != nil {
					t.Fatal(err)
				}
				if m[tc.checkKey] != tc.checkVal {
					t.Fatalf("%s=%v want %v (json=%s)", tc.checkKey, m[tc.checkKey], tc.checkVal, got)
				}
			}
		})
	}
}

func TestIsEmptyReasoningOnlyReply(t *testing.T) {
	if !IsEmptyReasoningOnlyReply(&schema.Message{Role: schema.Assistant, ReasoningContent: "hmm..."}) {
		t.Fatal("expected reasoning-only reply detected")
	}
	if !IsEmptyReasoningOnlyReply(&schema.Message{Role: schema.Assistant, Content: "<think>thinking only</think>  "}) {
		t.Fatal("expected <think>-only content detected")
	}
	if IsEmptyReasoningOnlyReply(&schema.Message{Role: schema.Assistant, ReasoningContent: "ok", Content: "Answer"}) {
		t.Fatal("reply with content is not empty")
	}
	if IsEmptyReasoningOnlyReply(&schema.Message{Role: schema.Assistant, ReasoningContent: "calling", ToolCalls: []schema.ToolCall{{ID: "1"}}}) {
		t.Fatal("reply with tool call is not empty")
	}
}

func TestReasoningEffortPayloadAcrossDialects(t *testing.T) {
	t.Run("openai", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&body)
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
		}))
		defer srv.Close()
		a, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "o3-mini", ReasoningEffort: "high"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
			t.Fatal(err)
		}
		if body["reasoning_effort"] != "high" {
			t.Fatalf("openai reasoning_effort=%v want high", body["reasoning_effort"])
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&body)
			io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
		}))
		defer srv.Close()
		a, err := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", Model: "claude-sonnet-4-5", MaxTokens: 1024, ReasoningEffort: "medium"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
			t.Fatal(err)
		}
		th, _ := body["thinking"].(map[string]any)
		if th["type"] != "enabled" || th["budget_tokens"] != float64(8192) {
			t.Fatalf("anthropic thinking=%#v", body["thinking"])
		}
		if mt, _ := body["max_tokens"].(float64); mt <= 8192 {
			t.Fatalf("anthropic max_tokens=%v must exceed thinking budget 8192", mt)
		}
	})

	t.Run("gemini", func(t *testing.T) {
		var body map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&body)
			io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
		}))
		defer srv.Close()
		a, err := NewAdapter(Config{Dialect: DialectGemini, BaseURL: srv.URL + "/v1beta", Model: "gemini-2.5-pro", ReasoningEffort: "low"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
			t.Fatal(err)
		}
		gen, _ := body["generationConfig"].(map[string]any)
		tc, _ := gen["thinkingConfig"].(map[string]any)
		if tc["thinkingBudget"] != float64(1024) {
			t.Fatalf("gemini thinkingConfig=%#v", gen["thinkingConfig"])
		}
	})
}

func TestModelRegistryRolesAndExpandedPresets(t *testing.T) {
	reg := NewDefaultRegistry()
	presets := reg.ListPresets()
	presetNames := map[string]bool{}
	for _, p := range presets {
		presetNames[p.Name] = true
	}
	for _, want := range []string{"OpenAI", "Anthropic", "Gemini", "DeepSeek", "Kimi Code", "GLM", "OpenRouter", "Ollama", "自定义"} {
		if !presetNames[want] {
			t.Fatalf("missing provider preset %q in %v", want, presetNames)
		}
	}
	fast := reg.ResolveRole(RoleFast, "gpt-4o")
	if fast.ID != "gpt-4o-mini" {
		t.Fatalf("expected OpenAI fast role -> gpt-4o-mini, got %+v", fast)
	}
	deep := reg.ResolveRole(RoleDeep, "deepseek-chat")
	if deep.ID != "deepseek-reasoner" {
		t.Fatalf("expected DeepSeek deep role -> deepseek-reasoner, got %+v", deep)
	}
	res := reg.ResolveRole(RoleResearch, "claude-sonnet-4-5")
	if res.ID != "claude-sonnet-4-5" {
		t.Fatalf("expected Anthropic research role -> claude-sonnet-4-5, got %+v", res)
	}
}

func TestOpenAIResponsesDialectGenerateAndStream(t *testing.T) {
	var gotPath, gotAccountHdr, gotAuthHdr string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAccountHdr = r.Header.Get("chatgpt-account-id")
		gotAuthHdr = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		if stream, _ := gotBody["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"plan \"}\n\n")
			io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello \"}\n\n")
			io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"world\"}\n\n")
			io.WriteString(w, "event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_1\",\"name\":\"lookup\",\"arguments\":\"\"}}\n\n")
			io.WriteString(w, "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":1,\"item_id\":\"fc_1\",\"delta\":\"{\\\"q\\\":\"}\n\n")
			io.WriteString(w, "event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"output_index\":1,\"item_id\":\"fc_1\",\"delta\":\"\\\"pcr\\\"}\"}\n\n")
			io.WriteString(w, "event: response.function_call_arguments.done\ndata: {\"type\":\"response.function_call_arguments.done\",\"output_index\":1,\"item_id\":\"fc_1\",\"name\":\"lookup\",\"arguments\":\"{\\\"q\\\":\\\"pcr\\\"}\"}\n\n")
			io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"gpt-5\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":7,\"total_tokens\":17,\"input_tokens_details\":{\"cached_tokens\":4}}}}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"gpt-5","status":"completed","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"think"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]},{"type":"function_call","id":"fc_9","call_id":"call_9","name":"lookup","arguments":"{\"x\":1}"}],"usage":{"input_tokens":20,"output_tokens":5,"total_tokens":25,"input_tokens_details":{"cached_tokens":6}}}`)
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{
		Dialect:         DialectOpenAIResponses,
		BaseURL:         srv.URL + "/backend-api/codex",
		APIKey:          "codex-jwt-token",
		Model:           "gpt-5",
		ReasoningEffort: "high",
		Headers:         map[string]string{"chatgpt-account-id": "acct_123"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tool := &schema.ToolInfo{
		Name:        "lookup",
		Desc:        "find",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{"q": {Type: schema.String, Required: true}}),
	}
	bound, err := a.WithTools([]*schema.ToolInfo{tool})
	if err != nil {
		t.Fatal(err)
	}
	input := []*schema.Message{
		{Role: schema.System, Content: "You are helpful."},
		schema.UserMessage("hi"),
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{ID: "call_0", Type: "function", Function: schema.FunctionCall{Name: "lookup", Arguments: `{"q":"init"}`}}}},
		schema.ToolMessage("ok", "call_0"),
	}

	// Non-streaming Generate.
	msg, err := bound.Generate(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/backend-api/codex/responses" {
		t.Fatalf("path=%q want /backend-api/codex/responses", gotPath)
	}
	if gotAccountHdr != "acct_123" || gotAuthHdr != "Bearer codex-jwt-token" {
		t.Fatalf("headers: auth=%q account=%q", gotAuthHdr, gotAccountHdr)
	}
	if gotBody["instructions"] != "You are helpful." || gotBody["store"] != false {
		t.Fatalf("unexpected request body: %#v", gotBody)
	}
	if rsn, _ := gotBody["reasoning"].(map[string]any); rsn["effort"] != "high" {
		t.Fatalf("unexpected reasoning field: %#v", gotBody["reasoning"])
	}
	items, _ := gotBody["input"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 converted input items, got %d: %#v", len(items), items)
	}
	if msg.ReasoningContent != "think" || msg.Content != "done" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_9" || msg.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != 6 {
		t.Fatalf("unexpected decoded response message: %+v meta=%+v", msg, msg.ResponseMeta)
	}

	// Streaming Stream (verifies no duplicated args when both delta + done arrive).
	sr, err := bound.Stream(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	var chunks []*schema.Message
	for {
		c, e := sr.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		chunks = append(chunks, c)
	}
	conc, err := schema.ConcatMessages(chunks)
	if err != nil {
		t.Fatal(err)
	}
	if conc.ReasoningContent != "plan " || conc.Content != "hello world" {
		t.Fatalf("unexpected stream content/reasoning: content=%q reasoning=%q", conc.Content, conc.ReasoningContent)
	}
	if len(conc.ToolCalls) != 1 || conc.ToolCalls[0].ID != "call_1" || conc.ToolCalls[0].Function.Name != "lookup" || conc.ToolCalls[0].Function.Arguments != `{"q":"pcr"}` {
		t.Fatalf("unexpected stream tool call: %+v", conc.ToolCalls)
	}
	if conc.ResponseMeta == nil || conc.ResponseMeta.Usage == nil || conc.ResponseMeta.Usage.TotalTokens != 17 || conc.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != 4 {
		t.Fatalf("unexpected stream usage: %+v", conc.ResponseMeta)
	}
}

func TestAnthropicOAuthBearerHeaders(t *testing.T) {
	var gotAuth, gotAPIKey, gotBeta, gotMode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotBeta = r.Header.Get("anthropic-beta")
		gotMode = r.Header.Get("X-Anthropic-Auth-Mode")
		io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)
	}))
	defer srv.Close()

	// 1. sk-ant-oat... token triggers Bearer + anthropic-beta and suppresses x-api-key.
	a1, err := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", APIKey: "sk-ant-oat01-xyz", Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a1.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sk-ant-oat01-xyz" || gotAPIKey != "" || !strings.Contains(gotBeta, "oauth-2025-04-20") || !strings.Contains(gotBeta, "claude-code-20250219") {
		t.Fatalf("sk-ant-oat headers wrong: auth=%q x-api-key=%q beta=%q", gotAuth, gotAPIKey, gotBeta)
	}

	// 2. Explicit X-Anthropic-Auth-Mode=bearer also triggers Bearer and strips internal header.
	gotAuth, gotAPIKey, gotBeta, gotMode = "", "", "", ""
	a2, err := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", APIKey: "custom-oauth-token", Model: "claude-sonnet-4-5", Headers: map[string]string{"X-Anthropic-Auth-Mode": "bearer"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a2.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer custom-oauth-token" || gotAPIKey != "" || gotMode != "" || !strings.Contains(gotBeta, "oauth-2025-04-20") {
		t.Fatalf("bearer header mode wrong: auth=%q x-api-key=%q beta=%q mode=%q", gotAuth, gotAPIKey, gotBeta, gotMode)
	}

	// 3. Normal sk-ant-api... key keeps standard x-api-key.
	gotAuth, gotAPIKey, gotBeta = "", "", ""
	a3, err := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", APIKey: "sk-ant-api03-regular", Model: "claude-sonnet-4-5"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a3.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if gotAPIKey != "sk-ant-api03-regular" || gotAuth != "" {
		t.Fatalf("regular api key headers wrong: auth=%q x-api-key=%q", gotAuth, gotAPIKey)
	}
}
