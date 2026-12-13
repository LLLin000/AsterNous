package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
)

const mockUsage = `"usage":{"prompt_tokens":123,"completion_tokens":7,"total_tokens":130,"prompt_tokens_details":{"cached_tokens":45}}`

// openAIMock serves OpenAI chat completions: SSE when streaming, JSON
// otherwise. Fixed usage: input 123 / cached 45 / output 7.
func openAIMock(t *testing.T, hang bool, entered chan struct{}) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if hang {
			if entered != nil {
				select {
				case entered <- struct{}{}:
				default:
				}
			}
			select {
			case done2 := <-r.Context().Done():
				_ = done2
			case after2 := <-time.After(10 * time.Second):
				_ = after2
			}
			return
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fl, _ := w.(http.Flusher)
			for _, line := range []string{
				`data: {"choices":[{"delta":{"role":"assistant","content":"Hello "}}]}`,
				`data: {"choices":[{"delta":{"content":"live"}}]}`,
				`data: {"choices":[{"delta":{},"finish_reason":"stop"}],` + mockUsage + `}`,
			} {
				_, _ = w.Write([]byte(line + "\n\n"))
				if fl != nil {
					fl.Flush()
				}
			}
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Hello live"},"finish_reason":"stop"}],` + mockUsage + `}`))
	}))
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func anyTurnText(store *ChatStore, substr string) bool {
	for _, tm := range store.Turns.Peek() {
		if !tm.Mine && strings.Contains(tm.Text.Peek(), substr) {
			return true
		}
	}
	return false
}

func TestLiveControllerSendAndUsage(t *testing.T) {
	srv := openAIMock(t, false, nil)
	defer srv.Close()
	store := NewChatStore()
	store.SetAPIKey("test-key")
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: t.TempDir(), SessionID: "test-send", DocID: "exp-01", Goal: "mock send",
	})
	defer func() { _ = ctrl.Close() }()
	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "mock-model"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	ctrl.Send("say hello", nil)
	waitFor(t, "streamed text delta", func() bool { return anyTurnText(store, "Hello live") })
	done := make(chan struct{})
	go func() { ctrl.Wait(); close(done) }()
	select {
	case d := <-done:
		_ = d
	case afterWait := <-time.After(10 * time.Second):
		_ = afterWait
		t.Fatal("controller goroutine did not finish")
	}
	u := store.Usage.Peek()
	if u.InputTokens != 123 || u.CachedTokens != 45 || u.OutputTokens != 7 {
		t.Fatalf("usage = %+v, want input=123 cached=45 output=7", u)
	}
	tr := store.Trace.Peek()
	if tr.TotalTurns < 1 || tr.CacheHitRate <= 0 {
		t.Fatalf("trace = %+v, want turns>=1 hitrate>0", tr)
	}
	waitFor(t, "streaming stops", func() bool { return !store.Streaming.Peek() })
}

func TestLiveControllerApprovalAndCancel(t *testing.T) {
	// No-key Send: informative error on a turn, no crash.
	{
		s2 := NewChatStore()
		c2 := NewLiveController(s2, ControllerConfig{VaultRoot: t.TempDir(), SessionID: "nokey"})
		defer func() { _ = c2.Close() }()
		c2.Send("hi", nil)
		waitFor(t, "no-key error turn", func() bool {
			for _, tm := range s2.Turns.Peek() {
				if !tm.Mine && strings.Contains(tm.Error.Peek(), "API key") {
					return true
				}
			}
			return false
		})
	}
	// Approval: RespondApproval without a session clears the card.
	store := NewChatStore()
	store.HydratePending(&asternous.ApprovalReq{InterruptID: "int-42", URI: "vault://exp.asterml", DiffPreview: "--- a\n+++ b\n-x\n+y\n"})
	ctrl := NewLiveController(store, ControllerConfig{VaultRoot: t.TempDir(), SessionID: "appr"})
	defer func() { _ = ctrl.Close() }()
	turns := store.Turns.Peek()
	if len(turns) != 1 || turns[0].Approval.Peek() == nil {
		t.Fatalf("pending not hydrated: %+v", turns)
	}
	ctrl.RespondApproval("int-42", true)
	if turns[0].Approval.Peek() != nil {
		t.Fatal("RespondApproval did not clear card")
	}
	if turns[0].Status.Peek() != agent.StatusCompleted {
		t.Fatalf("status = %v, want completed", turns[0].Status.Peek())
	}
	// Cancel a hanging live Send cleanly.
	entered := make(chan struct{}, 1)
	srv := openAIMock(t, true, entered)
	defer srv.Close()
	store.SetAPIKey("test-key")
	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "mock-model"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	ctrl.Send("hang", nil)
	select {
	case <-entered:
	case afterIn := <-time.After(10 * time.Second):
		_ = afterIn
		t.Fatal("mock never entered")
	}
	ctrl.Cancel()
	done := make(chan struct{})
	go func() { ctrl.Wait(); close(done) }()
	select {
	case d := <-done:
		_ = d
	case afterWait := <-time.After(10 * time.Second):
		_ = afterWait
		t.Fatal("cancel did not finish goroutine")
	}
	waitFor(t, "streaming stops after cancel", func() bool { return !store.Streaming.Peek() })
	if err := ctrl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := ctrl.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
