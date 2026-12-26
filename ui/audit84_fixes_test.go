package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/model"
)

func TestAudit84_P0_1_UpdateContextPreservesPendingAskUserAndStreaming(t *testing.T) {
	var callNum atomic.Int32
	var seenAnswerMu sync.Mutex
	var seenAnswerPayload string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)
		step := callNum.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		if step == 1 {
			chunk1 := `{"id":"c1","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_ask_1","type":"function","function":{"name":"ask_user","arguments":"{\"question\":\"请选择孔板规格\",\"options\":[\"96 孔板\",\"384 孔板\"]}"}}]}}]}`
			chunk2 := `{"id":"c1","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`
			_, _ = io.WriteString(w, "data: "+chunk1+"\n\n")
			_, _ = io.WriteString(w, "data: "+chunk2+"\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		seenAnswerMu.Lock()
		seenAnswerPayload = bodyStr
		seenAnswerMu.Unlock()

		chunk1 := `{"id":"c2","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{"role":"assistant","content":"已按 96 孔板继续规划。"}}]}`
		chunk2 := `{"id":"c2","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
		_, _ = io.WriteString(w, "data: "+chunk1+"\n\n")
		_, _ = io.WriteString(w, "data: "+chunk2+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	vault := t.TempDir()
	var uiMu sync.Mutex
	store := NewChatStore()
	store.SetAPIKey("test-key")
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: vault,
		SessionID: "audit84-ask-tab-switch",
		DocID:     "exp-alpha",
		PostFn:    makeTestPostFn(&uiMu),
	})
	defer func() { _ = ctrl.Close() }()

	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "mock-model"
	if err := ctrl.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}

	ctrl.Send("帮我设计实验", nil)
	ctrl.Wait()

	origSess := ctrl.session()
	if origSess == nil {
		t.Fatal("expected live session after Send")
	}
	pending := origSess.PendingApproval()
	if pending == nil {
		t.Fatal("expected pending ask_user approval after turn 1")
	}

	// Simulate user switching tabs to Pantry/Calendar while ask_user is pending.
	ctrl.UpdateContext(LiveContext{
		VaultRoot:       vault,
		DocID:           "pantry-tab",
		DocPath:         filepath.Join(vault, "other.asterml"),
		ActiveSelection: "reagent-bsa",
	})

	if ctrl.session() != origSess {
		t.Fatal("UpdateContext must NOT tear down live session while PendingApproval != nil")
	}
	if ctrl.session().PendingApproval() == nil {
		t.Fatal("PendingApproval must remain intact across tab switch")
	}

	// Answering ask_user after tab switch must resume the exact turn and complete cleanly.
	ctrl.RespondApprovalWithAnswer(pending.InterruptID, true, "96 孔板")
	ctrl.Wait()

	seenAnswerMu.Lock()
	gotPayload := seenAnswerPayload
	seenAnswerMu.Unlock()
	if !strings.Contains(gotPayload, "96 孔板") {
		t.Fatalf("expected resumed LLM request to include user's ask_user answer, got: %s", gotPayload)
	}

	// Also verify UpdateContext during active Streaming keeps session & bus alive.
	uiMu.Lock()
	store.Streaming.Set(true)
	uiMu.Unlock()
	ctrl.UpdateContext(LiveContext{
		VaultRoot:       vault,
		DocID:           "calendar-tab",
		DocPath:         filepath.Join(vault, "calendar.asterml"),
		ActiveSelection: "day-2",
	})
	if ctrl.session() != origSess {
		t.Fatal("UpdateContext must NOT tear down live session while Streaming == true")
	}
	uiMu.Lock()
	store.Streaming.Set(false)
	uiMu.Unlock()

	// Once idle, a new tab switch tears down stale session so next Send opens updated context.
	ctrl.UpdateContext(LiveContext{
		VaultRoot: vault,
		DocID:     "exp-beta",
		DocPath:   "",
	})
	if ctrl.session() != nil {
		t.Fatal("expected idle UpdateContext with changed DocID to reset session for fresh context")
	}
}

func TestAudit84_P0_1_RespondApprovalRecoversNilSessionAndReportsFailure(t *testing.T) {
	// 1. Cold-restart recovery: session is nil, credentials exist, persisted checkpoint on disk.
	var callNum atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		step := callNum.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if step == 1 {
			chunk1 := `{"id":"c1","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_ask_recover","type":"function","function":{"name":"ask_user","arguments":"{\"question\":\"确认稀释倍数？\",\"options\":[\"1:10\",\"1:100\"]}"}}]}}]}`
			chunk2 := `{"id":"c1","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`
			_, _ = io.WriteString(w, "data: "+chunk1+"\n\ndata: "+chunk2+"\n\ndata: [DONE]\n\n")
		} else {
			chunk1 := `{"id":"c2","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{"role":"assistant","content":"已按 1:10 恢复执行。"}}]}`
			chunk2 := `{"id":"c2","object":"chat.completion.chunk","model":"mock-model","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
			_, _ = io.WriteString(w, "data: "+chunk1+"\n\ndata: "+chunk2+"\n\ndata: [DONE]\n\n")
		}
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	vault := t.TempDir()
	var uiMu sync.Mutex
	store1 := NewChatStore()
	store1.SetAPIKey("test-key")
	ctrl1 := NewLiveController(store1, ControllerConfig{
		VaultRoot: vault,
		SessionID: "audit84-cold-recover",
		PostFn:    makeTestPostFn(&uiMu),
	})
	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "mock-model"
	if err := ctrl1.ApplySettings(context.Background(), st); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	ctrl1.Send("开始稀释", nil)
	ctrl1.Wait()
	pending := ctrl1.session().PendingApproval()
	if pending == nil {
		t.Fatal("expected persisted checkpoint pending approval")
	}
	_ = ctrl1.Close()

	// Re-create controller WITHOUT calling ApplySettings (c.sess == nil) and answer directly.
	store2 := NewChatStore()
	store2.SetAPIKey("test-key")
	store2.Settings.Set(st)
	store2.HydratePending(pending)
	ctrl2 := NewLiveController(store2, ControllerConfig{
		VaultRoot: vault,
		SessionID: "audit84-cold-recover",
		PostFn:    makeTestPostFn(&uiMu),
	})
	defer func() { _ = ctrl2.Close() }()
	if ctrl2.session() != nil {
		t.Fatal("expected nil session before RespondApprovalWithAnswer")
	}
	ctrl2.RespondApprovalWithAnswer(pending.InterruptID, true, "1:10")
	ctrl2.Wait()
	if ctrl2.session() == nil {
		t.Fatal("expected ensureSession to reopen session and resume approval")
	}
	if callNum.Load() < 2 {
		t.Fatalf("expected resumed LLM turn after ensureSession, calls=%d", callNum.Load())
	}
	_ = ctrl2.Close()

	// 2. When ensureSession fails (no API key), surface clean LastError instead of silent drop.
	for _, k := range []string{"ASTERNOUS_API_KEY", "DEEPSEEK_API_KEY", "OPENAI_API_KEY", "OPENCODE_API_KEY"} {
		t.Setenv(k, "")
	}
	asEmpty, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	storeErr := NewChatStore()
	uiMu.Lock()
	storeErr.HydratePending(&asternous.ApprovalReq{InterruptID: "int-nokey", URI: "vault://exp.asterml", DiffPreview: "x"})
	uiMu.Unlock()
	ctrlErr := NewLiveController(storeErr, ControllerConfig{
		VaultRoot: t.TempDir(),
		SessionID: "audit84-nokey",
		AuthStore: asEmpty,
		PostFn:    makeTestPostFn(&uiMu),
	})
	defer func() { _ = ctrlErr.Close() }()
	ctrlErr.ApproveForSession("int-nokey")
	if storeErr.LastError.Peek() == nil {
		t.Fatal("expected LastError populated when ApproveForSession cannot open session")
	}
}

func TestAudit84_P0_2_AuthStoreTakesPriorityOverLegacyAPIKeyAndPostLoginAdoption(t *testing.T) {
	t.Setenv("OPENCODE_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("ASTERNOUS_API_KEY", "sk-legacy-env-key")

	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if err := as.SaveAPIKey("opencode-go", "oc-store-priority-key", "OpenCode Go"); err != nil {
		t.Fatalf("SaveAPIKey(opencode-go): %v", err)
	}

	store := NewChatStore()
	store.SetAPIKey("sk-legacy-memory-key") // simulate hydrateNousSecrets legacy key
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: t.TempDir(),
		AuthStore: as,
	})
	defer func() { _ = ctrl.Close() }()

	ocSettings := DefaultSettings()
	ocSettings.ModelID = "deepseek-v4.1-flash"
	ocSettings.BaseURL = model.OpenCodeGoDefaultBaseURL
	ocSettings.Dialect = asternous.DialectOpenAI

	// 1. auth.Store MUST win over legacy store.APIKey() for opencode-go.
	gotKey, _ := ctrl.resolveCredentialFor(ocSettings)
	if gotKey != "oc-store-priority-key" {
		t.Fatalf("resolveCredentialFor(opencode-go) = %q, want %q", gotKey, "oc-store-priority-key")
	}

	// 2. Post-login adoption MUST adopt opencode-go default model even when legacy store.APIKey() is non-empty.
	adopted := store.AdoptProviderDefaultModel("opencode-go", false)
	if adopted != "deepseek-v4.1-flash" {
		t.Fatalf("AdoptProviderDefaultModel(opencode-go) = %q, want deepseek-v4.1-flash", adopted)
	}
	if gotBase := store.Settings.Peek().BaseURL; gotBase != model.OpenCodeGoDefaultBaseURL {
		t.Fatalf("adopted BaseURL = %q, want %q", gotBase, model.OpenCodeGoDefaultBaseURL)
	}

	// 3. When opencode-go has NO credential in auth.Store, NEVER leak another provider's legacy key.
	if err := as.Delete("opencode-go"); err != nil {
		t.Fatalf("Delete(opencode-go): %v", err)
	}
	leakedKey, _ := ctrl.resolveCredentialFor(ocSettings)
	if leakedKey != "" {
		t.Fatalf("expected empty credential for unconfigured opencode-go, got leaked key %q", leakedKey)
	}
	if store.IsProviderAuthenticated("opencode-go") {
		t.Fatal("opencode-go must NOT report authenticated from legacy store.APIKey()")
	}

	// 4. Legacy fallback still works for DeepSeek when auth.Store has no deepseek entry.
	dsSettings := DefaultSettings()
	dsKey, _ := ctrl.resolveCredentialFor(dsSettings)
	if dsKey != "sk-legacy-memory-key" {
		t.Fatalf("expected legacy store.APIKey() fallback for unconfigured deepseek, got %q", dsKey)
	}
}

func TestAudit84_P1_3_SubagentEventsDoNotSpawnGhostTurnsOrStopParentStreaming(t *testing.T) {
	store := NewChatStore()
	parent := store.BeginUserTurn("做综合检索", "turn-parent")
	store.PushSteering("补充核对阴性对照")
	if !store.Streaming.Peek() {
		t.Fatal("expected parent Streaming=true")
	}
	initialTurns := len(store.Turns.Peek())

	// Subagent progress attaches cleanly to parent turn.
	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventSubagentProgress,
		ParentTurnID: "turn-parent",
		AgentID:      "sub-1",
		Text:         "started: audit plate",
	})

	// Child runLoop lifecycle events on shared bus must be ignored by parent UI.
	childEvents := []control.HarnessEvent{
		{Kind: control.EventTurnStarted, TurnID: "sub-1", AgentID: "sub-1", ParentTurnID: "turn-parent"},
		{Kind: control.EventToolStarted, TurnID: "sub-1", AgentID: "sub-1", ParentTurnID: "turn-parent", ToolName: "read", CallID: "sub-call-1"},
		{Kind: control.EventToolResult, TurnID: "sub-1", AgentID: "sub-1", ParentTurnID: "turn-parent", ToolName: "read", CallID: "sub-call-1", ToolOutput: "ok"},
		{Kind: control.EventTextDelta, TurnID: "sub-1", AgentID: "sub-1", ParentTurnID: "turn-parent", Text: "child internal text"},
		{Kind: control.EventError, TurnID: "sub-1", AgentID: "sub-1", ParentTurnID: "turn-parent", Error: "child error"},
		{Kind: control.EventTurnCompleted, TurnID: "sub-1", AgentID: "sub-1", ParentTurnID: "turn-parent"},
	}
	for _, ev := range childEvents {
		store.ApplyEvent(ev)
	}

	if gotTurns := len(store.Turns.Peek()); gotTurns != initialTurns {
		t.Fatalf("subagent child events spawned ghost turns: got %d, want %d", gotTurns, initialTurns)
	}
	if !store.Streaming.Peek() {
		t.Fatal("subagent EventTurnCompleted/EventError must NOT flip parent Streaming=false")
	}
	if len(store.PendingSteerings.Peek()) != 1 {
		t.Fatalf("subagent EventTurnCompleted must NOT clear parent PendingSteerings, got %v", store.PendingSteerings.Peek())
	}
	if parent.Text.Peek() != "" {
		t.Fatalf("subagent EventTextDelta leaked into parent text: %q", parent.Text.Peek())
	}

	// Subagent error progress cleanly terminates spinner on parent turn.
	store.ApplyEvent(control.HarnessEvent{
		Kind:         control.EventSubagentProgress,
		ParentTurnID: "turn-parent",
		AgentID:      "sub-1",
		IsError:      true,
		Error:        "research sub-context produced empty output",
		Text:         "research sub-context produced empty output",
	})
	subs := store.TurnExtOf("turn-parent").Subagents.Peek()
	if len(subs) != 1 || !subs[0].Done || !subs[0].IsError {
		t.Fatalf("expected terminated error subagent status, got %+v", subs)
	}
}

func TestAudit84_P1_4_ControllerPopulatesAndUpdatesStoreVaultRoot(t *testing.T) {
	dir1 := t.TempDir()
	dir2 := t.TempDir()

	// Write a tiny PNG inside dir1 and verify vault:// loads via store.VaultRoot.
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 10, G: 200, B: 120, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir1, "fig.png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	store := NewChatStore()
	ctrl := NewLiveController(store, ControllerConfig{VaultRoot: "  " + dir1 + "  "})
	defer func() { _ = ctrl.Close() }()

	if store.VaultRoot != dir1 {
		t.Fatalf("NewLiveController store.VaultRoot = %q, want %q", store.VaultRoot, dir1)
	}
	src, err := loadLocalMarkdownImage(store.VaultRoot, "vault://fig.png")
	if err != nil || src == nil {
		t.Fatalf("expected vault://fig.png to load from store.VaultRoot, got src=%v err=%v", src, err)
	}

	ctrl.UpdateContext(LiveContext{VaultRoot: dir2})
	if store.VaultRoot != dir2 {
		t.Fatalf("UpdateContext store.VaultRoot = %q, want %q", store.VaultRoot, dir2)
	}
}

func TestAudit84_P1_5_LoginOverlayThreadSafeAndSoftFailureSelectsModel(t *testing.T) {
	// Local server returning HTTP 401 to trigger deterministic soft validation failure.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer failSrv.Close()

	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	// Pin runtime base URL for opencode-go to failSrv so ValidateCredential returns fast 401 without network.
	as.SetRuntimeOverride(auth.Credential{
		ProviderID: "opencode-go",
		Kind:       "api_key",
		APIKey:     "oc-soft-fail-key",
		BaseURL:    failSrv.URL,
		Dialect:    model.DialectOpenAI,
	})

	store := NewChatStore()
	store.SetAuthStore(as)
	store.SetAPIKey("sk-legacy-key") // verify soft failure STILL adopts opencode-go model despite legacy key!
	store.OpenOverlay(OverlayLogin, "opencode-go")

	selectedCh := make(chan string, 1)
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnSelectModel: func(modelID string) {
				select {
				case selectedCh <- modelID:
				default:
				}
			},
		})
	}, 960, 720, ui.TesterOptions{})
	tt.Frame()

	// Focus password input by label, type API key, and click 连接.
	if err := tt.Click("OpenCode Go API 密钥"); err != nil {
		t.Fatalf("click OpenCode Go API 密钥 failed: %v (texts=%v)", err, tt.Texts())
	}
	tt.Type("oc-soft-fail-key")
	tt.Frame()
	if err := tt.Click("连接"); err != nil {
		t.Fatalf("click 连接 failed: %v (texts=%v)", err, tt.Texts())
	}

	deadline := time.Now().Add(3 * time.Second)
	var selected string
	for time.Now().Before(deadline) {
		tt.Frame()
		select {
		case selected = <-selectedCh:
		default:
		}
		if selected != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if selected != "deepseek-v4.1-flash" {
		t.Fatalf("expected cb.OnSelectModel(deepseek-v4.1-flash) on soft validation failure, got %q (texts=%v)", selected, tt.Texts())
	}
	if got := store.SelectedModel.Peek(); got != "deepseek-v4.1-flash" {
		t.Fatalf("store.SelectedModel = %q, want deepseek-v4.1-flash", got)
	}
}

func TestAudit84_P1_7_OneMillionContextCompactionThreshold(t *testing.T) {
	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if err := as.SaveAPIKey("opencode-go", "oc-1m-key", "OpenCode Go"); err != nil {
		t.Fatalf("SaveAPIKey: %v", err)
	}

	cases := []struct {
		modelID string
		dialect asternous.ModelDialect
		minCW   int
	}{
		{modelID: "deepseek-v4.1-flash", dialect: asternous.DialectOpenAI, minCW: 1_000_000},
		{modelID: "muse-ember-1.1", dialect: asternous.DialectOpenAIResponses, minCW: 1_048_576},
	}

	reg := model.NewDefaultRegistry()
	for _, tc := range cases {
		// 1. Registry.ProfileFor
		regProf := reg.ProfileFor(tc.dialect, tc.modelID)
		if regProf.ContextWindow < tc.minCW {
			t.Errorf("Registry.ProfileFor(%s).ContextWindow = %d, want >= %d", tc.modelID, regProf.ContextWindow, tc.minCW)
		}
		if thresh := regProf.EffectiveCompactionThreshold(); thresh < 600_000 || thresh > model.DefaultCompactionTokenCeiling {
			t.Errorf("Registry.ProfileFor(%s).EffectiveCompactionThreshold() = %d, want in [600000, %d]", tc.modelID, thresh, model.DefaultCompactionTokenCeiling)
		}

		// 2. LiveController.ApplySettings -> Session.Config.ModelProfile
		store := NewChatStore()
		ctrl := NewLiveController(store, ControllerConfig{
			VaultRoot: t.TempDir(),
			AuthStore: as,
		})
		st := DefaultSettings()
		st.Dialect = tc.dialect
		st.BaseURL = model.OpenCodeGoDefaultBaseURL
		st.ModelID = tc.modelID
		if err := ctrl.ApplySettings(context.Background(), st); err != nil {
			_ = ctrl.Close()
			t.Fatalf("ApplySettings(%s) failed: %v", tc.modelID, err)
		}
		sess := ctrl.session()
		if sess == nil || sess.Config.ModelProfile == nil {
			_ = ctrl.Close()
			t.Fatalf("ApplySettings(%s) produced nil session or ModelProfile", tc.modelID)
		}
		if sess.Config.ModelProfile.ContextWindow < tc.minCW {
			t.Errorf("session(%s).ContextWindow = %d, want >= %d", tc.modelID, sess.Config.ModelProfile.ContextWindow, tc.minCW)
		}
		if thresh := sess.Config.ModelProfile.EffectiveCompactionThreshold(); thresh < 600_000 || thresh > model.DefaultCompactionTokenCeiling {
			t.Errorf("session(%s).EffectiveCompactionThreshold() = %d, want in [600000, %d]", tc.modelID, thresh, model.DefaultCompactionTokenCeiling)
		}
		_ = ctrl.Close()
	}
}

var _ = json.Marshal
