package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestAnthropicCacheControlFallbackOn4xxAnd200SSEError(t *testing.T) {
	t.Run("HTTP 400 rejecting cache_control retries stripped", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			body, _ := io.ReadAll(r.Body)
			if n == 1 {
				if !strings.Contains(string(body), "cache_control") {
					t.Errorf("first request expected cache_control, got %s", string(body))
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"unknown field cache_control"}}`))
				return
			}
			if strings.Contains(string(body), "cache_control") {
				t.Errorf("retry request must strip cache_control, got %s", string(body))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"recovered"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`))
		}))
		defer srv.Close()

		a, err := NewAdapter(Config{
			Dialect:           DialectAnthropic,
			BaseURL:           srv.URL,
			APIKey:            "test",
			Model:             "claude-sonnet",
			EnablePromptCache: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		msg, err := a.Generate(context.Background(), []*schema.Message{
			schema.SystemMessage("sys"),
			schema.UserMessage("hi"),
		})
		if err != nil {
			t.Fatalf("Generate failed: %v", err)
		}
		if msg.Content != "recovered" || calls.Load() != 2 {
			t.Fatalf("got content=%q calls=%d, want recovered / 2", msg.Content, calls.Load())
		}
	})

	t.Run("HTTP 200 SSE first-frame cache_control error retries stripped", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = w.Write([]byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"cache_control ephemeral unsupported\"}}\n\n"))
				return
			}
			if strings.Contains(string(body), "cache_control") {
				t.Errorf("stream retry must strip cache_control, got %s", string(body))
			}
			_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok-stream\"}}\n\n"))
		}))
		defer srv.Close()

		a, err := NewAdapter(Config{
			Dialect:           DialectAnthropic,
			BaseURL:           srv.URL,
			APIKey:            "test",
			Model:             "claude-sonnet",
			EnablePromptCache: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		sr, err := a.Stream(context.Background(), []*schema.Message{
			schema.SystemMessage("sys"),
			schema.UserMessage("hi"),
		})
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		defer sr.Close()
		var got string
		for {
			ch, rerr := sr.Recv()
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				t.Fatalf("Recv error: %v", rerr)
			}
			got += ch.Content
		}
		if got != "ok-stream" || calls.Load() != 2 {
			t.Fatalf("got %q calls=%d, want ok-stream / 2", got, calls.Load())
		}
	})
}

func TestGeminiThoughtSignatureRoundTrip(t *testing.T) {
	a, err := NewAdapter(Config{
		Dialect: DialectGemini,
		BaseURL: "https://example.invalid",
		Model:   "gemini-2.5-pro",
	})
	if err != nil {
		t.Fatal(err)
	}
	rawResp := []byte(`{
		"candidates": [{
			"content": {
				"parts": [
					{"text": "let me verify the plate", "thought": true},
					{"functionCall": {"name": "read", "args": {"uri": "asterml://current/raw"}}, "thoughtSignature": "sig_abc_123"}
				]
			},
			"finishReason": "STOP"
		}],
		"usageMetadata": {"promptTokenCount": 50, "candidatesTokenCount": 20, "totalTokenCount": 70}
	}`)

	decoded, err := a.decode(rawResp)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if decoded.ReasoningContent != "let me verify the plate" {
		t.Fatalf("expected thought part mapped to ReasoningContent, got %q", decoded.ReasoningContent)
	}
	if len(decoded.ToolCalls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(decoded.ToolCalls))
	}

	// Now serialize a follow-up request containing decoded assistant message + tool result.
	reqBytes, _, err := a.request([]*schema.Message{
		schema.UserMessage("inspect plate"),
		decoded,
		{Role: schema.Tool, ToolCallID: "read", ToolName: "read", Content: `{"ok":true}`},
	}, nil, false)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(reqBytes, &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(reqBytes), `"thoughtSignature":"sig_abc_123"`) {
		t.Fatalf("expected thoughtSignature round-tripped in Gemini request, got %s", string(reqBytes))
	}
}
