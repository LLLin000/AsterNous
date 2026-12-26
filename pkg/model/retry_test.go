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

func TestBackoffJitterRangeAndHeaders(t *testing.T) {
	// 1. 75–100% jitter range on exponential backoff.
	baseCfg := RetryConfig{
		MaxAttempts:    4,
		InitialBackoff: 100 * time.Millisecond,
		MaxBackoff:     500 * time.Millisecond,
	}
	lowCfg := baseCfg
	lowCfg.JitterRand = func() float64 { return 0.0 }
	if d := backoffFor(lowCfg, 1, &APIError{StatusCode: 500}); d != 75*time.Millisecond {
		t.Fatalf("attempt 1 low jitter=%v want 75ms", d)
	}
	if d := backoffFor(lowCfg, 2, &APIError{StatusCode: 500}); d != 150*time.Millisecond {
		t.Fatalf("attempt 2 low jitter=%v want 150ms", d)
	}
	highCfg := baseCfg
	highCfg.JitterRand = func() float64 { return 1.0 }
	if d := backoffFor(highCfg, 1, &APIError{StatusCode: 500}); d != 100*time.Millisecond {
		t.Fatalf("attempt 1 high jitter=%v want 100ms", d)
	}
	if d := backoffFor(highCfg, 4, &APIError{StatusCode: 500}); d != 500*time.Millisecond {
		t.Fatalf("attempt 4 capped high jitter=%v want 500ms", d)
	}

	// Default random jitter stays strictly within [75%, 100%] of 100ms.
	for i := 0; i < 30; i++ {
		d := backoffFor(baseCfg, 1, &APIError{StatusCode: 429})
		if d < 75*time.Millisecond || d > 100*time.Millisecond {
			t.Fatalf("random jitter %v outside [75ms, 100ms]", d)
		}
	}

	// 2. Header parsing: retry-after-ms, Retry-After (seconds + HTTP-date), x-ratelimit-reset*.
	now := time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)

	h1 := http.Header{"Retry-After-Ms": []string{"250"}, "Retry-After": []string{"5"}}
	if d := ParseRetryAfterHeader(h1, now); d != 250*time.Millisecond {
		t.Fatalf("retry-after-ms=%v want 250ms", d)
	}

	h2 := http.Header{"Retry-After": []string{"3"}}
	if d := ParseRetryAfterHeader(h2, now); d != 3*time.Second {
		t.Fatalf("Retry-After secs=%v want 3s", d)
	}

	h3 := http.Header{"Retry-After": []string{now.Add(4 * time.Second).Format(http.TimeFormat)}}
	if d := ParseRetryAfterHeader(h3, now); d != 4*time.Second {
		t.Fatalf("Retry-After HTTP-date=%v want 4s", d)
	}

	h4 := http.Header{"X-Ratelimit-Reset-Requests": []string{"150ms"}, "X-Ratelimit-Reset-Tokens": []string{"1.5s"}}
	if d := ParseRetryAfterHeader(h4, now); d != 1500*time.Millisecond {
		t.Fatalf("x-ratelimit-reset=%v want 1.5s", d)
	}

	h5 := http.Header{"Anthropic-Ratelimit-Tokens-Reset": []string{now.Add(12 * time.Second).Format(time.RFC3339)}}
	if d := ParseRetryAfterHeader(h5, now); d != 12*time.Second {
		t.Fatalf("anthropic reset RFC3339=%v want 12s", d)
	}

	// Cap huge header at defaultMaxRetryAfter (60s) and config MaxRetryAfter.
	hHuge := http.Header{"Retry-After": []string{"9999"}}
	if d := ParseRetryAfterHeader(hHuge, now); d != defaultMaxRetryAfter {
		t.Fatalf("capped Retry-After=%v want %v", d, defaultMaxRetryAfter)
	}
	capCfg := baseCfg
	capCfg.MaxRetryAfter = 20 * time.Millisecond
	if d := backoffFor(capCfg, 1, &APIError{StatusCode: 429, RetryAfter: 5 * time.Second}); d != 20*time.Millisecond {
		t.Fatalf("config MaxRetryAfter cap=%v want 20ms", d)
	}
}

func TestRetryUsesRetryAfterMsHeader(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("retry-after-ms", "5")
			w.WriteHeader(429)
			_, _ = w.Write([]byte("slow down"))
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer srv.Close()
	a, _ := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test"})
	m := NewRetryingModel(a, RetryConfig{MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: 5 * time.Millisecond, MaxRetryAfter: 10 * time.Millisecond})
	msg, err := m.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || msg.Content != "ok" || calls.Load() != 2 {
		t.Fatalf("msg=%+v err=%v calls=%d", msg, err, calls.Load())
	}
}

func TestIsContextOverflowError(t *testing.T) {
	if !IsContextOverflowError(&APIError{StatusCode: 400, Body: `{"error":{"code":"context_length_exceeded","message":"maximum context length exceeded"}}`}) {
		t.Fatal("expected 400 context_length_exceeded to match")
	}
	if !IsContextOverflowError(&APIError{StatusCode: 400, Body: `{"error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`}) {
		t.Fatal("expected Anthropic prompt is too long to match")
	}
	if !IsContextOverflowError(&APIError{StatusCode: 413, Body: "request too large"}) {
		t.Fatal("expected 413 to match")
	}
	if IsContextOverflowError(&APIError{StatusCode: 400, Body: "invalid JSON syntax"}) {
		t.Fatal("generic 400 must not match overflow")
	}
	if IsContextOverflowError(&APIError{StatusCode: 429, Body: "rate limit"}) {
		t.Fatal("429 must not match overflow")
	}
}

func TestRetryOnRetryCallbackAndFailover(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("retry-after-ms", "5")
			w.WriteHeader(429)
			_, _ = w.Write([]byte("rate limited"))
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer srv.Close()

	a, err := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test"})
	if err != nil {
		t.Fatal(err)
	}

	type retryEvt struct {
		attempt int
		max     int
		wait    time.Duration
		reason  string
	}
	var cfgEvents []retryEvt
	var ctxEvents []retryEvt
	m := NewRetryingModel(a, RetryConfig{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
		OnRetry: func(attempt, maxAttempts int, wait time.Duration, reason string) {
			cfgEvents = append(cfgEvents, retryEvt{attempt, maxAttempts, wait, reason})
		},
	})
	ctx := WithRetryObserver(context.Background(), func(attempt, maxAttempts int, wait time.Duration, reason string) {
		ctxEvents = append(ctxEvents, retryEvt{attempt, maxAttempts, wait, reason})
	})
	msg, err := m.Generate(ctx, []*schema.Message{schema.UserMessage("hi")})
	if err != nil || msg.Content != "ok" {
		t.Fatalf("msg=%+v err=%v", msg, err)
	}
	if len(cfgEvents) != 1 || cfgEvents[0].attempt != 1 || cfgEvents[0].max != 3 || cfgEvents[0].wait != 5*time.Millisecond {
		t.Fatalf("unexpected cfg OnRetry events: %+v", cfgEvents)
	}
	if len(ctxEvents) != 1 || ctxEvents[0].attempt != 1 {
		t.Fatalf("unexpected ctx OnRetry events: %+v", ctxEvents)
	}

	// Verify failover invokes OnRetry when switching from primary to fallback.
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		_, _ = w.Write([]byte("down"))
	}))
	defer primary.Close()
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"backup"},"finish_reason":"stop"}]}`)
	}))
	defer secondary.Close()

	pa, _ := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: primary.URL + "/v1", Model: "p"})
	sa, _ := NewAdapter(Config{Dialect: DialectOpenAI, BaseURL: secondary.URL + "/v1", Model: "s"})

	var failovers []retryEvt
	fm := NewFailoverModel(
		NewRetryingModel(pa, RetryConfig{
			MaxAttempts: 1,
			OnRetry: func(attempt, maxAttempts int, wait time.Duration, reason string) {
				failovers = append(failovers, retryEvt{attempt, maxAttempts, wait, reason})
			},
		}),
		sa,
	)
	msg, err = fm.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")})
	if err != nil || msg.Content != "backup" {
		t.Fatalf("failover msg=%+v err=%v", msg, err)
	}
	if len(failovers) != 1 || failovers[0].attempt != 1 || failovers[0].max != 2 {
		t.Fatalf("expected 1 failover callback, got %+v", failovers)
	}
}

