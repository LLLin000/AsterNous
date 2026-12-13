package model

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
)

func TestRetry429ThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			_, _ = w.Write([]byte("rate limited"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer srv.Close()
	a, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewRetryingModel(a, RetryConfig{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond})
	msg, err := m.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != "ok" {
		t.Fatalf("content=%q", msg.Content)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d want 2", calls.Load())
	}
}

func TestRetry400NoRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(400)
		_, _ = w.Write([]byte("bad request"))
	}))
	defer srv.Close()
	a, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewRetryingModel(a, RetryConfig{MaxAttempts: 3, InitialBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond})
	_, err = m.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err == nil {
		t.Fatal("want error")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err type %T: %v", err, err)
	}
	if apiErr.StatusCode != 400 {
		t.Fatalf("status=%d", apiErr.StatusCode)
	}
	if apiErr.Retryable() {
		t.Fatal("400 must not be retryable")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d want 1", calls.Load())
	}
}

func TestFailoverFallsBackOn500(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("boom"))
	}))
	defer primary.Close()
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"fallback"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer secondary.Close()
	pa, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: primary.URL + "/v1", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	sa, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: secondary.URL + "/v1", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewFailoverModel(pa, sa)
	msg, err := m.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != "fallback" {
		t.Fatalf("content=%q", msg.Content)
	}
}

func TestReasoningContentNonStreaming(t *testing.T) {
	cases := []struct {
		name     string
		dialect  Dialect
		basePath string
		response string
	}{
		{"openai", DialectOpenAI, "/v1", `{"choices":[{"message":{"role":"assistant","content":"ans","reasoning_content":"think-oai"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`},
		{"anthropic", DialectAnthropic, "/v1", `{"content":[{"type":"thinking","thinking":"think-ant"},{"type":"text","text":"ans"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.response)
			}))
			defer srv.Close()
			a, err := NewAdapter(Config{Dialect: tc.dialect, BaseURL: srv.URL + tc.basePath, Model: "test"})
			if err != nil {
				t.Fatal(err)
			}
			msg, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
			if err != nil {
				t.Fatal(err)
			}
			want := "think-oai"
			if tc.dialect == DialectAnthropic {
				want = "think-ant"
			}
			if msg.ReasoningContent != want {
				t.Fatalf("reasoning=%q want %q", msg.ReasoningContent, want)
			}
			if msg.Content != "ans" {
				t.Fatalf("content=%q", msg.Content)
			}
		})
	}
}

func TestReasoningContentStreaming(t *testing.T) {
	cases := []struct {
		name     string
		dialect  Dialect
		basePath string
		events   string
	}{
		{"openai", DialectOpenAI, "/v1", "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think-\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"reasoning_content\":\"oai\",\"content\":\"ans\"}}]}\n\ndata: [DONE]\n\n"},
		{"anthropic", DialectAnthropic, "/v1", "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"think-ant\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"ans\"}}\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.events)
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
			want := "think-oai"
			if tc.dialect == DialectAnthropic {
				want = "think-ant"
			}
			if got.ReasoningContent != want {
				t.Fatalf("reasoning=%q want %q chunks=%v", got.ReasoningContent, want, chunks)
			}
			if got.Content != "ans" {
				t.Fatalf("content=%q", got.Content)
			}
		})
	}
}
