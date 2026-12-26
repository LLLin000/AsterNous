package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LLLin000/AsterCore/asterviz"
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

func waitForLocked(t *testing.T, mu *sync.Mutex, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := cond()
		mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func makeTestPostFn(mu *sync.Mutex) func(func()) {
	return func(fn func()) {
		mu.Lock()
		defer mu.Unlock()
		fn()
	}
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
	var uiMu sync.Mutex
	store := NewChatStore()
	store.SetAPIKey("test-key")
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: t.TempDir(), SessionID: "test-send", DocID: "exp-01", Goal: "mock send",
		PostFn: makeTestPostFn(&uiMu),
	})
	defer func() { _ = ctrl.Close() }()
	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "mock-model"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	ctrl.Send("say hello", nil)
	waitForLocked(t, &uiMu, "streamed text delta", func() bool { return anyTurnText(store, "Hello live") })
	done := make(chan struct{})
	go func() { ctrl.Wait(); close(done) }()
	select {
	case d := <-done:
		_ = d
	case afterWait := <-time.After(10 * time.Second):
		_ = afterWait
		t.Fatal("controller goroutine did not finish")
	}
	waitForLocked(t, &uiMu, "streaming stops", func() bool { return !store.Streaming.Peek() })
	uiMu.Lock()
	u := store.Usage.Peek()
	tr := store.Trace.Peek()
	uiMu.Unlock()
	if u.InputTokens != 123 || u.CachedTokens != 45 || u.OutputTokens != 7 {
		t.Fatalf("usage = %+v, want input=123 cached=45 output=7", u)
	}
	if tr.TotalTurns < 1 || tr.CacheHitRate <= 0 {
		t.Fatalf("trace = %+v, want turns>=1 hitrate>0", tr)
	}
}

func TestLiveControllerApprovalAndCancel(t *testing.T) {
	// No-key Send: informative error on a turn, no crash.
	{
		var uiMu2 sync.Mutex
		s2 := NewChatStore()
		c2 := NewLiveController(s2, ControllerConfig{VaultRoot: t.TempDir(), SessionID: "nokey", PostFn: makeTestPostFn(&uiMu2)})
		defer func() { _ = c2.Close() }()
		c2.Send("hi", nil)
		waitForLocked(t, &uiMu2, "no-key error turn", func() bool {
			for _, tm := range s2.Turns.Peek() {
				if !tm.Mine && strings.Contains(tm.Error.Peek(), "API 密钥") {
					return true
				}
			}
			return false
		})
	}
	// Approval: RespondApproval without a session clears the card.
	var uiMu sync.Mutex
	store := NewChatStore()
	store.HydratePending(&asternous.ApprovalReq{InterruptID: "int-42", URI: "vault://exp.asterml", DiffPreview: "--- a\n+++ b\n-x\n+y\n"})
	ctrl := NewLiveController(store, ControllerConfig{VaultRoot: t.TempDir(), SessionID: "appr", PostFn: makeTestPostFn(&uiMu)})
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
	waitForLocked(t, &uiMu, "streaming stops after cancel", func() bool { return !store.Streaming.Peek() })
	if err := ctrl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := ctrl.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestLiveControllerWave3A_LedgerSceneMutateRestoreAndEnvFallback(t *testing.T) {
	// Ensure explicit env fallback works in-memory without persisting the key.
	for _, k := range []string{"ASTERNOUS_API_KEY", "DEEPSEEK_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("ASTERNOUS_API_KEY", "env-fallback-key")

	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("title: Test\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var uiMu1 sync.Mutex
	store1 := NewChatStore()
	ctrl1 := NewLiveController(store1, ControllerConfig{
		VaultRoot: vault,
		SessionID: "sess-w3a",
		DocID:     "exp-01",
		Goal:      "wave3a",
		DocPath:   docPath,
		PostFn:    makeTestPostFn(&uiMu1),
	})
	st := DefaultSettings()
	if err := ctrl1.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings with env fallback failed: %v", err)
	}
	if store1.APIKey() != "" {
		t.Fatalf("env fallback must stay in-memory and not mutate store.APIKey()")
	}

	// Upsert a CandidateOption then promote it via OnUpsertLedger.
	if err := store1.OnUpsertLedger(asternous.WorkspaceEntry{
		ID:      "cand-1",
		Kind:    asternous.StateCandidateOption,
		Summary: "96-well plate",
	}); err != nil {
		t.Fatalf("OnUpsertLedger: %v", err)
	}
	waitForLocked(t, &uiMu1, "ledger updated from bus", func() bool {
		l := store1.Ledger.Peek()
		return len(l) == 1 && l[0].Kind == asternous.StateCandidateOption
	})

	// Mutate a scene via OnMutateScene so it persists to .scenes.json.
	sc, err := asterviz.ComposeInteractiveScene("sc-w3a", []byte(`{"id":"sc-w3a","title":"Dilution","size":"small","inputs":[{"id":"n","label":"N","value":4,"step":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := sc.SnapshotJSON()
	if err := store1.OnMutateScene("sc-w3a", string(snap)); err != nil {
		t.Fatalf("OnMutateScene: %v", err)
	}
	if err := ctrl1.Close(); err != nil {
		t.Fatal(err)
	}

	// Restarted controller/store on same VaultRoot + SessionID + DocID + DocPath
	// must immediately hydrate both Ledger and restored scenes.
	var uiMu2 sync.Mutex
	store2 := NewChatStore()
	ctrl2 := NewLiveController(store2, ControllerConfig{
		VaultRoot: vault,
		SessionID: "sess-w3a",
		DocID:     "exp-01",
		Goal:      "wave3a",
		DocPath:   docPath,
		PostFn:    makeTestPostFn(&uiMu2),
	})
	defer func() { _ = ctrl2.Close() }()
	if err := ctrl2.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("reopened ApplySettings: %v", err)
	}
	if len(store2.Ledger.Peek()) != 1 || store2.Ledger.Peek()[0].ID != "cand-1" {
		t.Fatalf("expected hydrated ledger on restart, got %+v", store2.Ledger.Peek())
	}
	if len(store2.Turns.Peek()) == 0 || store2.sceneCards["sc-w3a"] == nil {
		t.Fatalf("expected restored scene sc-w3a mounted immediately on restart")
	}
	if store2.sceneCards["sc-w3a"].Scene.Inputs["n"].Value != 4 {
		t.Fatalf("expected restored scene value n=4, got %v", store2.sceneCards["sc-w3a"].Scene.Inputs["n"].Value)
	}
}

func TestLiveControllerLocalhostKeylessAndStreamIncludeUsage(t *testing.T) {
	for _, k := range []string{"ASTERNOUS_API_KEY", "DEEPSEEK_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(k, "")
	}

	var srvMu sync.Mutex
	var sawIncludeUsage bool
	var sawAuthHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHdr := r.Header.Get("Authorization")
		if r.URL.Path == "/v1/models" {
			srvMu.Lock()
			sawAuthHeader = authHdr
			srvMu.Unlock()
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		var body struct {
			Stream        bool `json:"stream"`
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		srvMu.Lock()
		sawAuthHeader = authHdr
		sawIncludeUsage = body.StreamOptions.IncludeUsage
		srvMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"local ok\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]," + mockUsage + "}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	for _, host := range []string{"http://localhost:11434/v1", "http://127.0.0.1:1234/v1", "http://[::1]:8000/v1"} {
		if !isLocalModelEndpoint(host) {
			t.Fatalf("expected %s to be detected as local endpoint", host)
		}
	}
	if isLocalModelEndpoint("https://api.openai.com/v1") {
		t.Fatal("remote endpoint must not bypass API key check")
	}

	// Replace 127.0.0.1 with localhost form to exercise keyless localhost connection + streaming usage.
	localURL := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + "/v1"
	var uiMu sync.Mutex
	store := NewChatStore()
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: t.TempDir(), SessionID: "local-keyless", DocID: "exp-local", Goal: "local llm",
		PostFn: makeTestPostFn(&uiMu),
	})
	defer func() { _ = ctrl.Close() }()

	st := DefaultSettings()
	st.BaseURL = localURL
	st.ModelID = "qwen2.5:14b"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings keyless localhost failed: %v", err)
	}
	if _, err := ctrl.TestConnection(context.Background(), st); err != nil {
		t.Fatalf("TestConnection keyless localhost failed: %v", err)
	}
	srvMu.Lock()
	gotAuth := sawAuthHeader
	srvMu.Unlock()
	if gotAuth != "" {
		t.Fatalf("expected empty Authorization header for keyless localhost, got %q", gotAuth)
	}

	ctrl.Send("hello local", nil)
	waitForLocked(t, &uiMu, "local streamed response", func() bool { return anyTurnText(store, "local ok") })
	ctrl.Wait()
	srvMu.Lock()
	gotIncludeUsage := sawIncludeUsage
	srvMu.Unlock()
	if !gotIncludeUsage {
		t.Fatal("expected stream_options.include_usage=true on OpenAI streaming request")
	}

	sess := ctrl.session()
	if sess == nil {
		t.Fatal("expected live session")
	}
	// Default ApprovalMode is ApprovalAutoEdit (workspace full permission inside VaultRoot).
	if sess.Config.AlwaysAskEdit || !sess.Config.AutoApproveEdit {
		t.Fatalf("expected default ApprovalAutoEdit (always=false auto=true), got always=%v auto=%v", sess.Config.AlwaysAskEdit, sess.Config.AutoApproveEdit)
	}
	if sess.Config.ModelProfile == nil || sess.Config.ModelProfile.ContextWindow <= 0 {
		t.Fatalf("expected ModelProfile plumbed onto SessionConfig, got %+v", sess.Config.ModelProfile)
	}

	// Verify explicit ApprovalAskEveryTime toggles AlwaysAskEdit=true, AutoApproveEdit=false on re-apply.
	st.ApprovalMode = asternous.ApprovalAskEveryTime
	st.AlwaysAskEdit = true
	st.ModelID = "claude-sonnet-4-5"
	st.Dialect = asternous.DialectAnthropic
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings ApprovalAskEveryTime failed: %v", err)
	}
	sess2 := ctrl.session()
	if !sess2.Config.AlwaysAskEdit || sess2.Config.AutoApproveEdit {
		t.Fatalf("expected ApprovalAskEveryTime (always=true auto=false), got always=%v auto=%v", sess2.Config.AlwaysAskEdit, sess2.Config.AutoApproveEdit)
	}
	if sess2.Config.ModelProfile == nil || sess2.Config.ModelProfile.ContextWindow != 200000 {
		t.Fatalf("expected claude-sonnet-4-5 200k profile, got %+v", sess2.Config.ModelProfile)
	}
}
