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
