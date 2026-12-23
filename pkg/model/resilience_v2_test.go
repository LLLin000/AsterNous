package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
