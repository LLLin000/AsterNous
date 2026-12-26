package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestGenerateDialects(t *testing.T) {
	cases := []struct {
		dialect  Dialect
		path     string
		response string
	}{
		{DialectOpenAI, "/v1/chat/completions", `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`},
		{DialectAnthropic, "/v1/messages", `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`},
		{DialectGemini, "/v1beta/models/test:generateContent", `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"totalTokenCount":3}}`},
	}
	for _, tc := range cases {
		t.Run(string(tc.dialect), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.path {
					t.Errorf("path=%s want %s", r.URL.Path, tc.path)
				}
				if r.Method != "POST" {
					t.Errorf("method=%s", r.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.response)
			}))
			defer srv.Close()
			a, err := NewAdapter(Config{Dialect: tc.dialect, BaseURL: srv.URL + "/v1", Model: "test", MaxTokens: 20})
			if tc.dialect == DialectGemini {
				a, err = NewAdapter(Config{Dialect: tc.dialect, BaseURL: srv.URL + "/v1beta", Model: "test", MaxTokens: 20})
			}
			if err != nil {
				t.Fatal(err)
			}
			msg, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			if msg.Content != "ok" {
				t.Fatalf("content=%q", msg.Content)
			}
			if msg.ResponseMeta == nil || msg.ResponseMeta.Usage == nil || msg.ResponseMeta.Usage.TotalTokens != 3 {
				t.Fatalf("usage=%+v", msg.ResponseMeta)
			}
		})
	}
}

func TestStreamDialects(t *testing.T) {
	cases := []struct {
		dialect                  Dialect
		basePath, suffix, events string
	}{
		{DialectOpenAI, "/v1", "/chat/completions", "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"type\":\"function\",\"function\":{\"name\":\"lookup\",\"arguments\":\"{\\\"x\\\":\"}}]}}]}\n\ndata: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"},
		{DialectAnthropic, "/v1", "/messages", "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a\"}}\n\nevent: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"c1\",\"name\":\"lookup\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"x\\\":1}\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":1}}\n\n"},
		{DialectGemini, "/v1beta", "/models/test:streamGenerateContent?alt=sse", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"a\"}]}}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"lookup\",\"args\":{\"x\":1}}}]}}]}\n\n"},
	}
	for _, tc := range cases {
		t.Run(string(tc.dialect), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.String() != tc.basePath+tc.suffix {
					t.Errorf("path=%s want %s", r.URL.String(), tc.basePath+tc.suffix)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.events)
			}))
			defer srv.Close()
			a, err := NewAdapter(Config{Dialect: tc.dialect, BaseURL: srv.URL + tc.basePath, Model: "test"})
			if err != nil {
				t.Fatal(err)
			}
			sr, err := a.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			defer sr.Close()
			var chunks []*schema.Message
			for {
				m, e := sr.Recv()
				if e == io.EOF {
					break
				}
				if e != nil {
					t.Fatal(e)
				}
				chunks = append(chunks, m)
			}
			got, e := schema.ConcatMessages(chunks)
			if e != nil {
				t.Fatal(e)
			}
			if got.Content != "a" {
				t.Fatalf("content=%q", got.Content)
			}
			if len(got.ToolCalls) != 1 {
				t.Fatalf("tools=%+v", got.ToolCalls)
			}
			if got.ToolCalls[0].Function.Name != "lookup" {
				t.Fatalf("tool=%+v", got.ToolCalls[0])
			}
			if tc.dialect == DialectOpenAI && got.ToolCalls[0].Function.Arguments != "{\"x\":1}" {
				t.Fatalf("args=%s", got.ToolCalls[0].Function.Arguments)
			}
		})
	}
}

func TestErrorStatusDialects(t *testing.T) {
	for _, d := range []Dialect{DialectOpenAI, DialectAnthropic, DialectGemini} {
		t.Run(string(d), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad request", http.StatusBadRequest) }))
			defer srv.Close()
			base := srv.URL + "/v1"
			if d == DialectGemini {
				base = srv.URL + "/v1beta"
			}
			a, err := NewAdapter(Config{Dialect: d, BaseURL: base, Model: "test"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err == nil || !strings.Contains(err.Error(), "400") {
				t.Fatalf("error=%v", err)
			}
			if _, err = a.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err == nil || !strings.Contains(err.Error(), "400") {
				t.Fatalf("stream error=%v", err)
			}
		})
	}
}

func cacheTools() []*schema.ToolInfo {
	mk := func(name string) *schema.ToolInfo {
		return &schema.ToolInfo{Name: name, Desc: name, ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{"k": {Type: schema.String, Required: true}})}
	}
	return []*schema.ToolInfo{mk("a"), mk("b")}
}

func TestAnthropicPromptCache(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":11,"cache_creation_input_tokens":3}}`)
	}))
	defer srv.Close()
	a, err := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", Model: "test", EnablePromptCache: true})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := a.WithTools(cacheTools())
	if err != nil {
		t.Fatal(err)
	}
	msg, err := bound.Generate(context.Background(), []*schema.Message{{Role: schema.System, Content: "sys"}, schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	sys, ok := got["system"].([]any)
	if !ok || len(sys) != 1 {
		t.Fatalf("system=%#v", got["system"])
	}
	block := sys[0].(map[string]any)
	if block["type"] != "text" || block["text"] != "sys" || block["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("system block=%v", block)
	}
	tools := got["tools"].([]any)
	if _, bad := tools[0].(map[string]any)["cache_control"]; bad {
		t.Fatalf("first tool unexpectedly cached: %v", tools[0])
	}
	if tools[1].(map[string]any)["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("last tool=%v", tools[1])
	}
	u := msg.ResponseMeta.Usage
	if u.PromptTokens != 19 || u.TotalTokens != 21 || u.PromptTokenDetails.CachedTokens != 11 || u.PromptTokenDetails.CacheWriteTokens != 3 {
		t.Fatalf("usage=%+v want prompt=19 total=21 cached=11 write=3", u)
	}

	// Disabled: plain string system, no cache_control on tools.
	got = nil
	a2, _ := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", Model: "test"})
	bound2, _ := a2.WithTools(cacheTools())
	if _, err := bound2.Generate(context.Background(), []*schema.Message{{Role: schema.System, Content: "sys"}, schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if got["system"] != "sys" {
		t.Fatalf("system (cache off)=%#v", got["system"])
	}
	if _, bad := got["tools"].([]any)[1].(map[string]any)["cache_control"]; bad {
		t.Fatalf("last tool cached while disabled: %v", got["tools"])
	}
}

func TestAnthropicStreamCacheTokens(t *testing.T) {
	events := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":5,\"output_tokens\":1,\"cache_read_input_tokens\":7,\"cache_creation_input_tokens\":2}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"a\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3,\"cache_read_input_tokens\":7,\"cache_creation_input_tokens\":2}}\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, events) }))
	defer srv.Close()
	a, err := NewAdapter(Config{Dialect: DialectAnthropic, BaseURL: srv.URL + "/v1", Model: "test", EnablePromptCache: true})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := a.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	var chunks []*schema.Message
	for {
		m, e := sr.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		chunks = append(chunks, m)
	}
	if chunks[0].ResponseMeta.Usage.PromptTokens != 14 {
		t.Fatalf("message_start PromptTokens=%d want 14 (5+7+2)", chunks[0].ResponseMeta.Usage.PromptTokens)
	}
	got, e := schema.ConcatMessages(chunks)
	if e != nil {
		t.Fatal(e)
	}
	if got.Content != "a" || got.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != 7 || got.ResponseMeta.Usage.PromptTokenDetails.CacheWriteTokens != 2 {
		t.Fatalf("content=%q usage=%+v", got.Content, got.ResponseMeta.Usage)
	}
}

func TestOpenAIPromptCacheKeyAndCachedTokens(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":1,"total_tokens":21,"prompt_tokens_details":{"cached_tokens":9}}}`)
	}))
	defer srv.Close()
	a, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test", EnablePromptCache: true, PromptCacheKey: "ses-1"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if got["prompt_cache_key"] != "ses-1" {
		t.Fatalf("prompt_cache_key=%v in %v", got["prompt_cache_key"], got)
	}
	if msg.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != 9 {
		t.Fatalf("cached=%+v", msg.ResponseMeta.Usage.PromptTokenDetails)
	}

	// No key: field omitted even when cache enabled.
	got = nil
	a2, _ := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test", EnablePromptCache: true})
	if _, err := a2.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if _, bad := got["prompt_cache_key"]; bad {
		t.Fatalf("prompt_cache_key present without key: %v", got)
	}
}

func TestOpenAIStreamCachedTokens(t *testing.T) {
	events := "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":1,\"total_tokens\":11,\"prompt_tokens_details\":{\"cached_tokens\":4}}}\n\ndata: [DONE]\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, events) }))
	defer srv.Close()
	a, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test", PromptCacheKey: "ses-1"})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := a.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	var chunks []*schema.Message
	for {
		m, e := sr.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		chunks = append(chunks, m)
	}
	got, e := schema.ConcatMessages(chunks)
	if e != nil {
		t.Fatal(e)
	}
	if got.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != 4 {
		t.Fatalf("cached=%+v", got.ResponseMeta.Usage)
	}
}

func TestDefaultProfile(t *testing.T) {
	cases := []struct {
		dialect    Dialect
		model      string
		wantCtx    int
		wantRatio  float64
		wantEffort string
		wantInject bool
	}{
		{DialectAnthropic, "claude-opus-4-1", 200000, 0.75, "high", false},
		{DialectAnthropic, "claude-haiku-3-5", 200000, 0.65, "low", true},
		{DialectGemini, "gemini-2.5-pro", 1000000, 0.69, "medium", true},
		{DialectOpenAI, "gpt-4o-mini", 128000, 0.65, "low", true},
		{DialectOpenAI, "gpt-5", 400000, 0.75, "high", false},
		{DialectOpenAI, "unknown-model", 128000, 0.65, "medium", true},
	}
	for _, tc := range cases {
		p := DefaultProfile(tc.dialect, tc.model)
		if p.Name != tc.model || p.Dialect != tc.dialect || p.ContextWindow != tc.wantCtx || p.CompactThresholdRatio != tc.wantRatio || p.ThinkingEffort != tc.wantEffort || p.InjectStepReminder != tc.wantInject {
			t.Fatalf("DefaultProfile(%q)=%+v want ctx=%d ratio=%v effort=%s inject=%v", tc.model, p, tc.wantCtx, tc.wantRatio, tc.wantEffort, tc.wantInject)
		}
	}
	if p := DefaultProfile(DialectOpenAI, ""); p.Name != string(DialectOpenAI) {
		t.Fatalf("empty-name profile=%+v", p)
	}
	// Verify 690K ceiling holds even for 1M and 2M context windows.
	p1m := DefaultProfile(DialectGemini, "gemini-2.5-pro")
	if got := p1m.EffectiveCompactionThreshold(); got != DefaultCompactionTokenCeiling {
		t.Fatalf("1M EffectiveCompactionThreshold=%d want %d", got, DefaultCompactionTokenCeiling)
	}
	p2m := ModelProfile{ContextWindow: 2_000_000, CompactThresholdRatio: 0.80}
	if got := p2m.EffectiveCompactionThreshold(); got != DefaultCompactionTokenCeiling {
		t.Fatalf("2M EffectiveCompactionThreshold=%d want %d", got, DefaultCompactionTokenCeiling)
	}
}

func TestWithToolsAndOptions(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer srv.Close()
	a, _ := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "original"})
	tool := &schema.ToolInfo{Name: "lookup", Desc: "find", ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{"key": {Type: schema.String, Required: true}})}
	bound, err := a.WithTools([]*schema.ToolInfo{tool})
	if err != nil {
		t.Fatal(err)
	}
	if a.tools != nil {
		t.Fatal("WithTools mutated original")
	}
	_, err = bound.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}, einomodel.WithModel("override"))
	if err != nil {
		t.Fatal(err)
	}
	if got["model"] != "override" || len(got["tools"].([]any)) != 1 {
		t.Fatalf("request=%v", got)
	}
}

func TestOpenAIExtraBodyReasoningAndCost(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		if stream, _ := got["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"provider\":\"Darkbloom\",\"model\":\"qwen/qwen4-35b-a3b\",\"choices\":[{\"delta\":{\"reasoning\":\"step\",\"content\":\"ok\"}}]}\n\n")
			io.WriteString(w, "data: {\"provider\":\"Darkbloom\",\"model\":\"qwen/qwen4-35b-a3b\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":12,\"total_tokens\":112,\"cost\":0.000012,\"prompt_tokens_details\":{\"cached_tokens\":40}}}\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		io.WriteString(w, `{"provider":"Darkbloom","model":"qwen/qwen4-35b-a3b","choices":[{"message":{"role":"assistant","reasoning":"think","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":8,"total_tokens":58,"cost":0.000008,"prompt_tokens_details":{"cached_tokens":20}}}`)
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{
		Dialect:            DialectOpenAI,
		BaseURL:            srv.URL + "/v1",
		Model:              "qwen/qwen4-35b-a3b",
		StreamIncludeUsage: true,
		ExtraBody: map[string]any{
			"provider": map[string]any{"sort": "price"},
			"model":    "must-not-override",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	msg, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if got["model"] != "qwen/qwen4-35b-a3b" {
		t.Fatalf("ExtraBody unexpectedly overrode core model field: %v", got["model"])
	}
	prov, _ := got["provider"].(map[string]any)
	if prov["sort"] != "price" {
		t.Fatalf("provider=%v", got["provider"])
	}
	if msg.ReasoningContent != "think" || msg.Extra["provider"] != "Darkbloom" || msg.Extra["cost_usd"] != 0.000008 {
		t.Fatalf("msg=%+v extra=%+v", msg, msg.Extra)
	}

	sr, err := a.Stream(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	defer sr.Close()
	var chunks []*schema.Message
	for {
		m, e := sr.Recv()
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		chunks = append(chunks, m)
	}
	so, _ := got["stream_options"].(map[string]any)
	if so["include_usage"] != true {
		t.Fatalf("stream_options=%v", got["stream_options"])
	}
	conc, err := schema.ConcatMessages(chunks)
	if err != nil {
		t.Fatal(err)
	}
	if conc.ReasoningContent != "step" || conc.Content != "ok" || conc.Extra["cost_usd"] != 0.000012 || conc.ResponseMeta.Usage.PromptTokenDetails.CachedTokens != 40 {
		t.Fatalf("concat=%+v extra=%+v", conc, conc.Extra)
	}
}

func TestAnthropicFourBreakpointAllocatorAndDecimation(t *testing.T) {
	a, err := NewAdapter(Config{
		Dialect:           DialectAnthropic,
		BaseURL:           "https://api.anthropic.com/v1",
		Model:             "claude-sonnet-4-5",
		EnablePromptCache: true,
		PromptCacheTTL:    "1h",
	})
	if err != nil {
		t.Fatal(err)
	}
	boundRaw, err := a.WithTools(cacheTools())
	if err != nil {
		t.Fatal(err)
	}
	bound := boundRaw.(*Adapter)

	// Build 19 non-system messages (indices 0..18).
	// Expect breakpoints on: system (1), last tool (1), messages[15] (decimation anchor i%15==0), messages[18] (last) = 4 total.
	msgs := []*schema.Message{schema.SystemMessage("L0 static system prefix")}
	for i := 0; i < 19; i++ {
		if i%2 == 0 {
			msgs = append(msgs, schema.UserMessage("user turn"))
		} else {
			msgs = append(msgs, schema.AssistantMessage("assistant reply", nil))
		}
	}
	body, _, err := bound.BuildRequestBody(msgs, true)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}

	// Count total cache_control blocks and inspect exact indices.
	sysCC := payload["system"].([]any)[0].(map[string]any)["cache_control"].(map[string]any)
	if sysCC["type"] != "ephemeral" || sysCC["ttl"] != "1h" {
		t.Fatalf("system cache_control=%v", sysCC)
	}
	tools := payload["tools"].([]any)
	toolCC := tools[len(tools)-1].(map[string]any)["cache_control"].(map[string]any)
	if toolCC["type"] != "ephemeral" || toolCC["ttl"] != "1h" {
		t.Fatalf("tool cache_control=%v", toolCC)
	}
	wireMsgs := payload["messages"].([]any)
	var marked []int
	for i, rawM := range wireMsgs {
		blocks := rawM.(map[string]any)["content"].([]any)
		for _, rawB := range blocks {
			if cc, ok := rawB.(map[string]any)["cache_control"].(map[string]any); ok {
				if cc["type"] != "ephemeral" || cc["ttl"] != "1h" {
					t.Fatalf("msg[%d] cache_control=%v", i, cc)
				}
				marked = append(marked, i)
			}
		}
	}
	if len(marked) != 2 || marked[0] != 15 || marked[1] != 18 {
		t.Fatalf("expected message breakpoints at [15 18], got %v", marked)
	}
}

func TestAnthropicTTLTwoStageDegradation(t *testing.T) {
	var seenCC []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		ccDesc := "none"
		if sysArr, ok := p["system"].([]any); ok && len(sysArr) > 0 {
			if cc, ok := sysArr[0].(map[string]any)["cache_control"].(map[string]any); ok {
				if ttl, ok := cc["ttl"].(string); ok {
					ccDesc = "ttl:" + ttl
				} else {
					ccDesc = "ephemeral"
				}
			}
		}
		seenCC = append(seenCC, ccDesc)
		switch ccDesc {
		case "ttl:1h":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"cache_control.ttl unsupported"}}`)
		case "ephemeral":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"cache_control extra_forbidden"}}`)
		default:
			_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"degraded-ok"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":2}}`)
		}
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{
		Dialect:           DialectAnthropic,
		BaseURL:           srv.URL + "/v1",
		Model:             "claude-sonnet-4-5",
		EnablePromptCache: true,
		PromptCacheTTL:    "1h",
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := a.Generate(context.Background(), []*schema.Message{schema.SystemMessage("sys"), schema.UserMessage("hi")})
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	if msg.Content != "degraded-ok" {
		t.Fatalf("content=%q", msg.Content)
	}
	if len(seenCC) != 3 || seenCC[0] != "ttl:1h" || seenCC[1] != "ephemeral" || seenCC[2] != "none" {
		t.Fatalf("expected 2-stage degradation [ttl:1h ephemeral none], got %v", seenCC)
	}

	// Next call remembers disabled state without wasting round-trips.
	seenCC = nil
	if _, err := a.Generate(context.Background(), []*schema.Message{schema.SystemMessage("sys"), schema.UserMessage("hi2")}); err != nil {
		t.Fatal(err)
	}
	if len(seenCC) != 1 || seenCC[0] != "none" {
		t.Fatalf("expected learned disabled cache state [none], got %v", seenCC)
	}
}

func TestAnthropicStreamTTLDegradationOnSSEError(t *testing.T) {
	var seenCC []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(r.Body).Decode(&p)
		ccDesc := "none"
		if sysArr, ok := p["system"].([]any); ok && len(sysArr) > 0 {
			if cc, ok := sysArr[0].(map[string]any)["cache_control"].(map[string]any); ok {
				if ttl, ok := cc["ttl"].(string); ok {
					ccDesc = "ttl:" + ttl
				} else {
					ccDesc = "ephemeral"
				}
			}
		}
		seenCC = append(seenCC, ccDesc)
		w.Header().Set("Content-Type", "text/event-stream")
		if ccDesc == "ttl:1h" {
			_, _ = io.WriteString(w, `event: error`+"\n"+`data: {"type":"error","error":{"type":"invalid_request_error","message":"cache_control ttl not supported"}}`+"\n\n")
			return
		}
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":3,\"output_tokens\":0,\"cache_read_input_tokens\":10,\"cache_creation_input_tokens\":2}}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{
		Dialect:           DialectAnthropic,
		BaseURL:           srv.URL + "/v1",
		Model:             "claude-sonnet-4-5",
		EnablePromptCache: true,
		PromptCacheTTL:    "1h",
	})
	if err != nil {
		t.Fatal(err)
	}
	sr, err := a.Stream(context.Background(), []*schema.Message{schema.SystemMessage("sys"), schema.UserMessage("hi")})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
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
	if len(seenCC) != 2 || seenCC[0] != "ttl:1h" || seenCC[1] != "ephemeral" {
		t.Fatalf("expected SSE fallback [ttl:1h ephemeral], got %v", seenCC)
	}
	if chunks[0].ResponseMeta.Usage.PromptTokens != 15 {
		t.Fatalf("expected PromptTokens=15 (3+10+2), got %d", chunks[0].ResponseMeta.Usage.PromptTokens)
	}
}

func TestOpenAIResponsesPromptCacheRetention(t *testing.T) {
	a, err := NewAdapter(Config{
		Dialect:              DialectOpenAIResponses,
		BaseURL:              "https://api.openai.com/v1",
		Model:                "gpt-5",
		EnablePromptCache:    true,
		PromptCacheKey:       "sess-24h",
		PromptCacheRetention: "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _, err := a.BuildRequestBody([]*schema.Message{schema.UserMessage("hi")}, true)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["prompt_cache_retention"] != "24h" {
		t.Fatalf("prompt_cache_retention=%v want 24h", payload["prompt_cache_retention"])
	}
	if payload["prompt_cache_key"] != "sess-24h" {
		t.Fatalf("prompt_cache_key=%v want sess-24h", payload["prompt_cache_key"])
	}

	// Disabled by default when retention is not opted in.
	a2, _ := NewAdapter(Config{
		Dialect:        DialectOpenAIResponses,
		BaseURL:        "https://api.openai.com/v1",
		Model:          "gpt-5",
		PromptCacheKey: "sess-default",
	})
	body2, _, _ := a2.BuildRequestBody([]*schema.Message{schema.UserMessage("hi")}, true)
	var payload2 map[string]any
	_ = json.Unmarshal(body2, &payload2)
	if _, exists := payload2["prompt_cache_retention"]; exists {
		t.Fatalf("unexpected prompt_cache_retention when not enabled: %v", payload2)
	}
}

func TestAnthropicAndGeminiCoalesceConsecutiveUserTurns(t *testing.T) {
	// Sequence mimicking parallel tool results followed by drained steering + budget wrap-up reminder
	// (or post-tool cancel followed by new user turn): MUST NEVER emit consecutive role:"user" entries!
	input := []*schema.Message{
		schema.SystemMessage("sys"),
		schema.UserMessage("Initial prompt"),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc-1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"a"}`}},
			{ID: "tc-2", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"code":"1+1"}`}},
		}),
		{Role: schema.Tool, ToolCallID: "tc-1", ToolName: "read", Content: `{"ok":true}`},
		{Role: schema.Tool, ToolCallID: "tc-2", ToolName: "eval", Content: `{"result":2}`},
		schema.UserMessage("[User Steering] Focus on BSA prep"),
		schema.UserMessage("<system-reminder>Step budget reached. Tools are now disabled for this turn.</system-reminder>"),
	}

	// 1. Anthropic
	anthMsgs, sysA, err := anthropicMessages(input)
	if err != nil {
		t.Fatalf("anthropicMessages failed: %v", err)
	}
	if sysA != "sys" {
		t.Fatalf("expected system 'sys', got %q", sysA)
	}
	if len(anthMsgs) != 3 {
		t.Fatalf("expected exactly 3 alternating Anthropic messages [user, assistant, user], got %d: %#v", len(anthMsgs), anthMsgs)
	}
	wantRolesA := []string{"user", "assistant", "user"}
	for i, want := range wantRolesA {
		m := anthMsgs[i].(map[string]any)
		if m["role"] != want {
			t.Fatalf("anthropic[%d].role = %v, want %s", i, m["role"], want)
		}
		if i > 0 {
			prev := anthMsgs[i-1].(map[string]any)
			if prev["role"] == "user" && m["role"] == "user" {
				t.Fatalf("consecutive role:user at %d-%d", i-1, i)
			}
		}
	}
	lastAnthBlocks := anthMsgs[2].(map[string]any)["content"].([]any)
	if len(lastAnthBlocks) != 4 {
		t.Fatalf("expected 4 coalesced blocks [tool_result, tool_result, text, text] in final Anthropic user message, got %d: %#v", len(lastAnthBlocks), lastAnthBlocks)
	}
	if lastAnthBlocks[0].(map[string]any)["type"] != "tool_result" ||
		lastAnthBlocks[1].(map[string]any)["type"] != "tool_result" ||
		lastAnthBlocks[2].(map[string]any)["type"] != "text" ||
		lastAnthBlocks[3].(map[string]any)["type"] != "text" {
		t.Fatalf("unexpected Anthropic block order: %#v", lastAnthBlocks)
	}

	// 2. Gemini
	gemContents, sysG, err := geminiContents(input)
	if err != nil {
		t.Fatalf("geminiContents failed: %v", err)
	}
	if sysG != "sys" {
		t.Fatalf("expected system 'sys', got %q", sysG)
	}
	if len(gemContents) != 3 {
		t.Fatalf("expected exactly 3 alternating Gemini contents [user, model, user], got %d: %#v", len(gemContents), gemContents)
	}
	wantRolesG := []string{"user", "model", "user"}
	for i, want := range wantRolesG {
		c := gemContents[i].(map[string]any)
		if c["role"] != want {
			t.Fatalf("gemini[%d].role = %v, want %s", i, c["role"], want)
		}
		if i > 0 {
			prev := gemContents[i-1].(map[string]any)
			if prev["role"] == "user" && c["role"] == "user" {
				t.Fatalf("consecutive Gemini role:user at %d-%d", i-1, i)
			}
		}
	}
	lastGemParts := gemContents[2].(map[string]any)["parts"].([]any)
	foundFuncResp := 0
	foundWrapText := false
	for _, rawPart := range lastGemParts {
		pm := rawPart.(map[string]any)
		if _, ok := pm["functionResponse"]; ok {
			foundFuncResp++
		}
		if txt, ok := pm["text"].(string); ok && strings.Contains(txt, "Step budget reached") {
			foundWrapText = true
		}
	}
	if foundFuncResp != 2 || !foundWrapText {
		t.Fatalf("expected 2 functionResponse parts + wrap-up text coalesced into single Gemini user turn, got %#v", lastGemParts)
	}
}

func TestOpenAIResponsesToolChoiceForbiddenCachePrefix(t *testing.T) {
	a, err := NewAdapter(Config{
		Dialect: DialectOpenAIResponses,
		BaseURL: "https://api.openai.com/v1",
		APIKey:  "k",
		Model:   "gpt-5",
	})
	if err != nil {
		t.Fatal(err)
	}
	bm, err := a.WithTools([]*schema.ToolInfo{{Name: "read", Desc: "read workspace"}})
	if err != nil {
		t.Fatal(err)
	}
	opts := []einomodel.Option{einomodel.WithToolChoice(schema.ToolChoiceForbidden)}

	// With tool history: omit both tools & tool_choice (never emit tool_choice:"none")
	// so Responses-compatible relays supporting only tool_choice:"auto" (e.g. muse-ember-1.1)
	// never reject forced wrap-up with HTTP 400.
	withHist := []*schema.Message{
		schema.SystemMessage("sys"),
		schema.UserMessage("hello"),
		schema.AssistantMessage("", []schema.ToolCall{{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}}}),
		{Role: schema.Tool, ToolCallID: "c1", ToolName: "read", Content: `{"ok":true}`},
		schema.UserMessage("wrap up"),
	}
	bodyHist, _, err := bm.(*Adapter).BuildRequestBodyWithOpts(withHist, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mHist map[string]any
	if err := json.Unmarshal(bodyHist, &mHist); err != nil {
		t.Fatal(err)
	}
	if _, hasTools := mHist["tools"]; hasTools {
		t.Fatalf("expected Responses with tool history to omit tools under ToolChoiceForbidden, got %s", string(bodyHist))
	}
	if _, hasTC := mHist["tool_choice"]; hasTC {
		t.Fatalf("expected Responses with tool history to omit tool_choice under ToolChoiceForbidden, got %s", string(bodyHist))
	}

	// Without tool history: omit tools & tool_choice completely.
	plain := []*schema.Message{
		schema.SystemMessage("sys"),
		schema.UserMessage("hello"),
	}
	bodyPlain, _, err := bm.(*Adapter).BuildRequestBodyWithOpts(plain, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mPlain map[string]any
	if err := json.Unmarshal(bodyPlain, &mPlain); err != nil {
		t.Fatal(err)
	}
	if _, hasTools := mPlain["tools"]; hasTools {
		t.Fatalf("expected Responses without tool history to omit tools, got %s", string(bodyPlain))
	}
	if _, hasTC := mPlain["tool_choice"]; hasTC {
		t.Fatalf("expected Responses without tool history to omit tool_choice, got %s", string(bodyPlain))
	}
}

