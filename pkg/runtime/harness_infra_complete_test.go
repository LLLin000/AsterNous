package runtime

import (
	"context"
	"errors"
	"fmt"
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

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/model"
)

type fakeWorkspaceHost struct {
	data map[string]string
}

func (f *fakeWorkspaceHost) ReadWorkspace(uri, _ string, _, _ int) (string, error) {
	if v, ok := f.data[uri]; ok {
		return v, nil
	}
	return "", fmt.Errorf("not found: %s", uri)
}

type cancelMidStreamModel struct {
	startedCh chan struct{}
	once      sync.Once
}

func (m *cancelMidStreamModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *cancelMidStreamModel) Generate(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return schema.AssistantMessage("unused", nil), nil
}

func (m *cancelMidStreamModel) Stream(ctx context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	sr, sw := schema.Pipe[*schema.Message](8)
	go func() {
		defer sw.Close()
		c1 := &schema.Message{Role: schema.Assistant, ReasoningContent: "Partial thinking..."}
		sw.Send(c1, nil)
		c2 := schema.AssistantMessage("Halfway streamed ", nil)
		sw.Send(c2, nil)
		c3 := schema.AssistantMessage("scientific reply", nil)
		c3.ResponseMeta = &schema.ResponseMeta{
			Usage: &schema.TokenUsage{PromptTokens: 120, CompletionTokens: 25},
		}
		sw.Send(c3, nil)
		m.once.Do(func() { close(m.startedCh) })
		<-ctx.Done()
		sw.Send(nil, ctx.Err())
	}()
	return sr, nil
}

type subagentStreamingModel struct {
	mu      sync.Mutex
	step    int
	blockCh chan struct{}
}

func (m *subagentStreamingModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *subagentStreamingModel) Generate(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return schema.AssistantMessage(`{"summary":"fallback"}`, nil), nil
}

func (m *subagentStreamingModel) Stream(ctx context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	m.mu.Lock()
	cur := m.step
	m.step++
	m.mu.Unlock()

	sr, sw := schema.Pipe[*schema.Message](8)
	go func() {
		defer sw.Close()
		if m.blockCh != nil {
			sw.Send(&schema.Message{Role: schema.Assistant, ReasoningContent: "Starting long audit..."}, nil)
			select {
			case m.blockCh <- struct{}{}:
			default:
			}
			<-ctx.Done()
			sw.Send(nil, ctx.Err())
			return
		}
		if cur == 0 {
			sw.Send(&schema.Message{Role: schema.Assistant, ReasoningContent: "Checking exp.asterml"}, nil)
			sw.Send(schema.AssistantMessage("", []schema.ToolCall{
				{ID: "sub-tc-1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.asterml"}`}},
			}), nil)
			return
		}
		c1 := schema.AssistantMessage(`{"summary":"Verified 100 uL `, nil)
		sw.Send(c1, nil)
		c2 := schema.AssistantMessage(`across 3 replicates","findings":["replicates=3"],"citations":["vault://exp.asterml"]}`, nil)
		c2.ResponseMeta = &schema.ResponseMeta{
			Usage: &schema.TokenUsage{PromptTokens: 210, CompletionTokens: 45},
		}
		sw.Send(c2, nil)
	}()
	return sr, nil
}

type failingTitleModel struct{}

func (m *failingTitleModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}
func (m *failingTitleModel) Generate(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return nil, errors.New("offline")
}
func (m *failingTitleModel) Stream(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("offline")
}

func TestHarnessInfra_RenameDeleteSearchListBranches(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	llm := &hookScriptModel{
		handler: func(step int, _ []*schema.Message) *schema.Message {
			switch step {
			case 0:
				return schema.AssistantMessage("Baseline CCK-8 protocol with 10 mM stock.", nil)
			case 1:
				return schema.AssistantMessage("Alternative DMSO vehicle plan.", nil)
			default:
				return schema.AssistantMessage("Secondary session note about Western blot.", nil)
			}
		},
	}

	s1, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "sess-alpha", DocID: "doc-cck8", Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s1.Close()

	res1, err := s1.Send(ctx, "Design CCK-8 assay", "")
	if err != nil {
		t.Fatal(err)
	}
	if res1.UserEntryID == "" || res1.EntryID == "" {
		t.Fatalf("expected live entry IDs on TurnResult, got %+v", res1)
	}

	// Fork a sibling branch from the user entry.
	if _, err := s1.Branch(res1.UserEntryID, "DMSO 备选"); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Send(ctx, "Try DMSO vehicle instead", ""); err != nil {
		t.Fatal(err)
	}
	branches := s1.ListBranches()
	if len(branches) != 2 {
		t.Fatalf("expected 2 sibling branches, got %d: %+v", len(branches), branches)
	}

	// Second session for search/delete tests.
	s2, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "sess-beta", DocID: "doc-wb", Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if _, err := s2.Send(ctx, "Check transfer buffer", ""); err != nil {
		t.Fatal(err)
	}

	sessionsDir := filepath.Join(vault, ".asterlab", "sessions")
	if err := RenameSession(sessionsDir, "sess-alpha", "Auto CCK-8", "auto"); err != nil {
		t.Fatal(err)
	}
	if err := RenameSession(sessionsDir, "sess-alpha", "用户自定义 CCK-8", "user"); err != nil {
		t.Fatal(err)
	}
	// Auto rename must NOT overwrite user title.
	if err := RenameSession(sessionsDir, "sess-alpha", "Should Not Overwrite", "auto"); err != nil {
		t.Fatal(err)
	}

	// Search by title.
	hits, err := SearchSessions(sessionsDir, "自定义")
	if err != nil || len(hits) != 1 || hits[0].ID != "sess-alpha" || hits[0].Title != "用户自定义 CCK-8" || hits[0].TitleSource != "user" {
		t.Fatalf("search by title mismatch: %+v err=%v", hits, err)
	}
	// Search by DocID.
	hits, err = SearchSessions(sessionsDir, "doc-wb")
	if err != nil || len(hits) != 1 || hits[0].ID != "sess-beta" {
		t.Fatalf("search by DocID mismatch: %+v err=%v", hits, err)
	}
	// Search by full-text entry content.
	hits, err = SearchSessions(sessionsDir, "Western blot")
	if err != nil || len(hits) != 1 || hits[0].ID != "sess-beta" || !strings.Contains(hits[0].MatchSnippet, "Western blot") {
		t.Fatalf("search by full-text mismatch: %+v err=%v", hits, err)
	}

	// Create a sibling subagent dir and verify DeleteSession cleans both.
	subDir := filepath.Join(sessionsDir, "sess-beta.subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "sub-1.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSession(sessionsDir, "sess-beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sessionsDir, "sess-beta.jsonl")); !os.IsNotExist(err) {
		t.Fatal("sess-beta.jsonl still exists after DeleteSession")
	}
	if _, err := os.Stat(subDir); !os.IsNotExist(err) {
		t.Fatal("sess-beta.subagents still exists after DeleteSession")
	}
}

func TestHarnessInfra_ClearHistory_CompactWithFocus_And_AutoTitle(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var seenCounts []int
	llm := &hookScriptModel{
		handler: func(_ int, msgs []*schema.Message) *schema.Message {
			seenCounts = append(seenCounts, len(msgs))
			// Distinguish auto-title prompt vs regular chat.
			if len(msgs) > 0 && strings.Contains(msgs[0].Content, "Generate a concise session title") {
				return schema.AssistantMessage(`"qPCR 引物稀释方案"`, nil)
			}
			return schema.AssistantMessage("Keep 10 uM primer stock at -20 C.", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-clear-focus", Model: llm, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Send(ctx, "Prepare qPCR primers at 10 uM", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Send(ctx, "What annealing temperature?", ""); err != nil {
		t.Fatal(err)
	}

	// CompactNowWithFocus anchors focus directive.
	compRes, err := sess.CompactNowWithFocus(ctx, "preserve 10 uM primer stock concentration")
	if err != nil {
		t.Fatalf("CompactNowWithFocus failed: %v", err)
	}
	foundFocus := false
	for _, inv := range compRes.Anchored {
		if inv.Kind == "compaction_focus" && strings.Contains(inv.Value, "10 uM primer stock") {
			foundFocus = true
		}
	}
	if !foundFocus {
		t.Fatalf("expected compaction_focus invariant anchored, got %+v", compRes.Anchored)
	}

	// AutoTitle with live model.
	title, err := sess.GenerateAutoTitle(ctx, "Prepare qPCR primers at 10 uM", "Keep 10 uM stock")
	if err != nil || title != "qPCR 引物稀释方案" {
		t.Fatalf("GenerateAutoTitle = (%q, %v), want %q", title, err, "qPCR 引物稀释方案")
	}

	// User rename locks title against subsequent GenerateAutoTitle calls.
	sessionsDir := filepath.Join(vault, ".asterlab", "sessions")
	if err := RenameSession(sessionsDir, "s-clear-focus", "我的固定标题", "user"); err != nil {
		t.Fatal(err)
	}
	title2, err := sess.GenerateAutoTitle(ctx, "New topic", "New reply")
	if err != nil || title2 != "我的固定标题" {
		t.Fatalf("GenerateAutoTitle overrode user title: (%q, %v)", title2, err)
	}

	// Local fallback auto-title when model fails.
	sessFallback, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-title-fallback", Model: &failingTitleModel{}, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sessFallback.Close()
	fbTitle, err := sessFallback.GenerateAutoTitle(ctx, "检查 @[PBS](pantry://item/pbs) 缓冲液配制。顺便看下pH。", "")
	if err != nil || fbTitle != "检查 @PBS 缓冲液配制" {
		t.Fatalf("fallback auto-title = (%q, %v), want %q", fbTitle, err, "检查 @PBS 缓冲液配制")
	}

	// ClearHistory resets LLM context so next Send sees ONLY [system, current_user].
	if err := sess.ClearHistory(ctx); err != nil {
		t.Fatalf("ClearHistory failed: %v", err)
	}
	seenCounts = nil
	if _, err := sess.Send(ctx, "Fresh start after clear", ""); err != nil {
		t.Fatal(err)
	}
	if len(seenCounts) == 0 || seenCounts[0] != 2 {
		t.Fatalf("expected 2 messages [system, fresh_user] after ClearHistory, got %v", seenCounts)
	}
	if len(sess.ListBranches()) < 2 {
		t.Fatalf("expected prior history preserved as sibling branch after ClearHistory, got %+v", sess.ListBranches())
	}
}

func TestHarnessInfra_CancelMidStreamPersistsPartialOutput(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	cm := &cancelMidStreamModel{startedCh: make(chan struct{})}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-cancel-partial",
		Model:           cm,
		Doc:             doc,
		Gate:            gate,
		Router:          router,
		EnableStreaming: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	errCh := make(chan error, 1)
	go func() {
		_, serr := sess.Send(ctx, "Long streaming analysis", "")
		errCh <- serr
	}()

	<-cm.startedCh
	sess.Cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Reload persisted history from disk and verify partial assistant output survived!
	entries, err := LoadHistoryMessages(vault, "s-cancel-partial")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 persisted entries (user + cancelled assistant), got %d: %+v", len(entries), entries)
	}
	asst := entries[1]
	if asst.Kind != "assistant" || !asst.Cancelled {
		t.Fatalf("expected cancelled assistant entry, got %+v", asst)
	}
	if asst.Content != "Halfway streamed scientific reply" || asst.Reasoning != "Partial thinking..." {
		t.Fatalf("partial output mismatch: content=%q reasoning=%q", asst.Content, asst.Reasoning)
	}

	// Verify EventTurnCancelled carried EntryID and UserEntryID.
	sess.Harness.Bus.Close()
	sawCancelEvt := false
	for ev := range evCh {
		if ev.Kind == control.EventTurnCancelled {
			sawCancelEvt = true
			if !ev.Cancelled || ev.EntryID != asst.ID || ev.UserEntryID != entries[0].ID {
				t.Fatalf("EventTurnCancelled missing EntryIDs/Cancelled: %+v", ev)
			}
		}
	}
	if !sawCancelEvt {
		t.Fatal("missing EventTurnCancelled")
	}
}

func TestHarnessInfra_LiveEntryIDs_Telemetry_And_RewindClearsPending(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var step atomic.Int32
	llm := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			n := step.Add(1)
			if n == 1 {
				msg := schema.AssistantMessage("Initial answer", nil)
				msg.ResponseMeta = &schema.ResponseMeta{
					Usage: &schema.TokenUsage{
						PromptTokens:     500,
						CompletionTokens: 80,
						PromptTokenDetails: schema.PromptTokenDetails{
							CachedTokens:     300,
							CacheWriteTokens: 120,
						},
					},
				}
				msg.Extra = map[string]any{"cost_usd": 0.0042, "resolved_model": "claude-sonnet-4-6"}
				return msg
			}
			// Turn 2: attempt an approval-gated edit.
			return schema.AssistantMessage("", []schema.ToolCall{
				{
					ID:   "tc-edit-1",
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "edit",
						Arguments: `{"uri":"asterml://current","old_text":"replicates: 3","new_text":"replicates: 6"}`,
					},
				},
			})
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:    vault,
		SessionID:    "s-live-entry",
		Model:        llm,
		Doc:          doc,
		Gate:         gate,
		Router:       router,
		ApprovalMode: ApprovalAskEveryTime,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	res1, err := sess.Send(ctx, "Summarize protocol", "")
	if err != nil {
		t.Fatal(err)
	}

	// Turn 2 triggers pending approval.
	res2, err := sess.Send(ctx, "Change replicates to 6", "")
	if err != nil {
		t.Fatal(err)
	}
	if res2.PendingApproval == nil || sess.PendingApproval() == nil {
		t.Fatal("expected pending approval on turn 2")
	}

	// Rewind to turn 1's assistant entry MUST clear stale s.pending and checkpoint file!
	if err := sess.Rewind(res1.EntryID); err != nil {
		t.Fatalf("Rewind failed: %v", err)
	}
	if sess.PendingApproval() != nil {
		t.Fatal("expected PendingApproval() == nil after Rewind")
	}
	if _, err := os.Stat(checkpointPath(vault, "s-live-entry")); !os.IsNotExist(err) {
		t.Fatal("expected pending checkpoint file deleted on Rewind")
	}

	// Inspect live events from Turn 1.
	sess.Harness.Bus.Close()
	sawStart, sawDone := false, false
	for ev := range evCh {
		if ev.TurnID != res1.TurnID {
			continue
		}
		if ev.Kind == control.EventTurnStarted {
			sawStart = true
			if ev.EntryID != "" || ev.UserEntryID != res1.UserEntryID {
				t.Fatalf("EventTurnStarted EntryID/UserEntryID mismatch: %+v vs %+v", ev, res1)
			}
		}
		if ev.Kind == control.EventTurnCompleted {
			sawDone = true
			if ev.EntryID != res1.EntryID || ev.UserEntryID != res1.UserEntryID {
				t.Fatalf("EventTurnCompleted EntryID mismatch: %+v vs %+v", ev, res1)
			}
			if ev.FirstTokenMs <= 0 || ev.CacheWriteTokens != 120 || ev.CostUSD != 0.0042 {
				t.Fatalf("EventTurnCompleted telemetry mismatch: %+v", ev)
			}
		}
	}
	if !sawStart || !sawDone {
		t.Fatalf("missing turn events: start=%v done=%v", sawStart, sawDone)
	}
}

func TestHarnessInfra_EventRetryAndEventSteeringDrained(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// 1. EventRetry via real retrying HTTP adapter (429 then 200).
	var httpCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if httpCalls.Add(1) == 1 {
			w.Header().Set("retry-after-ms", "5")
			w.WriteHeader(429)
			_, _ = w.Write([]byte("rate limited"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
	}))
	defer srv.Close()

	adapter, err := model.NewAdapter(model.Config{Dialect: model.DialectOpenAI, BaseURL: srv.URL + "/v1", Model: "test-retry"})
	if err != nil {
		t.Fatal(err)
	}
	retrying := model.NewRetryingModel(adapter, model.RetryConfig{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
	})

	sessRetry, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-retry-ev", Model: retrying, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	evCh, unsub := sessRetry.Harness.Bus.Subscribe(32)
	defer unsub()
	if _, err := sessRetry.Send(ctx, "hello retry", ""); err != nil {
		t.Fatal(err)
	}
	sessRetry.Close()

	sawRetry := false
	for ev := range evCh {
		if ev.Kind == control.EventRetry {
			sawRetry = true
			if ev.RetryAttempt != 1 || ev.RetryMax != 3 || ev.RetryWaitMs != 5 {
				t.Fatalf("unexpected EventRetry payload: %+v", ev)
			}
		}
	}
	if !sawRetry {
		t.Fatal("expected EventRetry emitted on EventBus")
	}

	// 2. EventSteeringDrained during mid-turn tool loop.
	var sessSteer *Session
	steerModel := &hookScriptModel{
		handler: func(step int, _ []*schema.Message) *schema.Message {
			if step == 0 {
				// Queue a steering message before the read tool finishes draining into step 1.
				sessSteer.Steer("Focus on dilution ratio")
				return schema.AssistantMessage("", []schema.ToolCall{
					{ID: "tc-r1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.asterml"}`}},
				})
			}
			return schema.AssistantMessage("Adjusted for dilution ratio", nil)
		},
	}
	sessSteer, err = OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-steer-ev", Model: steerModel, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	steerCh, steerUnsub := sessSteer.Harness.Bus.Subscribe(32)
	defer steerUnsub()
	if _, err := sessSteer.Send(ctx, "Audit protocol", ""); err != nil {
		t.Fatal(err)
	}
	sessSteer.Close()

	sawDrained := false
	for ev := range steerCh {
		if ev.Kind == control.EventSteeringDrained && strings.Contains(ev.Text, "Focus on dilution ratio") {
			sawDrained = true
		}
	}
	if !sawDrained {
		t.Fatal("expected EventSteeringDrained emitted when steering was consumed")
	}
}

func TestHarnessInfra_InlineURIRefs_ActivePageContext_And_VaultInstructions_KVCacheSafe(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// 1. Write > 8 KB .asterlab/instructions.md to verify frozen L0 loading + 8 KB cap.
	instrDir := filepath.Join(vault, ".asterlab")
	if err := os.MkdirAll(instrDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bigInstr := "Always use sterile PBS for cell washes.\n" + strings.Repeat("Rule line for lab SOP.\n", 500)
	if err := os.WriteFile(filepath.Join(instrDir, "instructions.md"), []byte(bigInstr), 0o644); err != nil {
		t.Fatal(err)
	}

	wsHost := &fakeWorkspaceHost{
		data: map[string]string{
			"pantry://item/pbs-10x":  "PBS 10x Stock, Lot #2026-01, 500 mL",
			"vivarium://cage/C-101":  "Cage C-101: 4x C57BL/6J male",
			"calendar://event/ev-1":  "Day 3 Harvest 09:00",
			"gallery://photo/img-1":  "Microscopy DAPI 20x",
			"krt://row/ab-1":         "Anti-GFP RRID:AB_123456",
			"run://step/s1":          "Step 1 seeding active",
			"timer://timer/t1":       "Incubation 30 min remaining",
		},
	}

	// Unit-verify ResolveInlineURIReferences across all 8 schemes + missing fallback + dedup + char cap.
	promptWithAll := "Check @[PBS](pantry://item/pbs-10x), @[PBS-dup](pantry://item/pbs-10x), " +
		"@[C101](vivarium://cage/C-101), @[Exp](vault://exp.asterml), " +
		"@[Harvest](calendar://event/ev-1), @[Img](gallery://photo/img-1), " +
		"@[Ab](krt://row/ab-1), @[Step1](run://step/s1), @[T1](timer://timer/t1), " +
		"@[Missing](pantry://item/deleted)"
	block, resolved := ResolveInlineURIReferences(ctx, promptWithAll, RefResolverDeps{
		VaultRoot: vault, Workspace: wsHost, Router: router,
	})
	if len(resolved) != 9 { // 10 tokens with 1 duplicate -> 9 unique
		t.Fatalf("expected 9 unique resolved refs, got %d", len(resolved))
	}
	if !strings.Contains(block, "<referenced_objects>") || !strings.Contains(block, "PBS 10x Stock") || !strings.Contains(block, "(未找到或已删除)") {
		t.Fatalf("unexpected referenced_objects block:\n%s", block)
	}

	// Verify 12-ref budget cap and 1200-char cap.
	var many strings.Builder
	bigMap := map[string]string{}
	for i := 1; i <= 15; i++ {
		u := fmt.Sprintf("pantry://item/r-%d", i)
		bigMap[u] = strings.Repeat("X", 2000)
		fmt.Fprintf(&many, "@[R%d](%s) ", i, u)
	}
	_, capped := ResolveInlineURIReferences(ctx, many.String(), RefResolverDeps{
		Workspace: &fakeWorkspaceHost{data: bigMap},
	})
	if len(capped) != DefaultMaxInlineRefs {
		t.Fatalf("expected %d capped refs, got %d", DefaultMaxInlineRefs, len(capped))
	}
	if !capped[0].Truncated || len([]rune(capped[0].Content)) > DefaultMaxInlineRefChars+32 {
		t.Fatalf("expected char cap truncation, got truncated=%v len=%d", capped[0].Truncated, len([]rune(capped[0].Content)))
	}

	// 2. Multi-turn KV-cache immutability verification with ActivePageContext + Vault Instructions + @Refs.
	var capturedSys []string
	var capturedUserMsgs []string
	llm := &hookScriptModel{
		handler: func(_ int, msgs []*schema.Message) *schema.Message {
			if len(msgs) > 0 && msgs[0].Role == schema.System {
				capturedSys = append(capturedSys, msgs[0].Content)
			}
			if len(msgs) > 0 {
				capturedUserMsgs = append(capturedUserMsgs, msgs[len(msgs)-1].Content)
			}
			return schema.AssistantMessage("Understood.", nil)
		},
	}

	customHost := &host.Host{Workspace: wsHost}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "s-kv-safe",
		Model:     llm,
		Host:      customHost,
		Doc:       doc,
		Gate:      gate,
		Router:    router,
		ActivePageContext: ActivePageContext{
			PageKind:        "pantry",
			PageTitle:       "Reagent Pantry",
			SelectedURIs:    []string{"pantry://item/pbs-10x"},
			SelectedSummary: "PBS 10x selected",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Check L0 vault instructions loaded and capped.
	if !strings.Contains(sess.Harness.Instruction, "Always use sterile PBS") {
		t.Fatalf("L0 prefix missing .asterlab/instructions.md content")
	}
	if !strings.Contains(sess.Harness.Instruction, "truncated at 8 KB") {
		t.Fatalf("expected 8 KB truncation notice in L0 prefix")
	}

	// Turn 1: has @ref + ActivePageContext (pantry).
	if _, err := sess.Send(ctx, "Check @[PBS](pantry://item/pbs-10x)", ""); err != nil {
		t.Fatal(err)
	}
	// Turn 2: identical ActivePageContext -> NO redundant <system-reminder>!
	if _, err := sess.Send(ctx, "Next step please", ""); err != nil {
		t.Fatal(err)
	}
	// Turn 3: change ActivePageContext -> new <system-reminder> appended ONLY to Turn 3!
	sess.SetActivePageContext(ActivePageContext{
		PageKind:        "vivarium",
		PageTitle:       "Animal Room",
		ModeLab:         true,
		SelectedURIs:    []string{"vivarium://cage/C-101"},
		SelectedSummary: "Cage C-101",
		FocusStep:       "Day 1 Dosing",
	})
	if _, err := sess.Send(ctx, "Check cage status", ""); err != nil {
		t.Fatal(err)
	}

	if len(capturedSys) != 3 || capturedSys[0] != capturedSys[1] || capturedSys[1] != capturedSys[2] {
		t.Fatal("L0 system prefix mutated across turns!")
	}
	if !strings.Contains(capturedUserMsgs[0], "<referenced_objects>") || !strings.Contains(capturedUserMsgs[0], "PageKind: pantry") {
		t.Fatalf("Turn 1 missing ref or pantry context: %s", capturedUserMsgs[0])
	}
	if strings.Contains(capturedUserMsgs[1], "<system-reminder>") {
		t.Fatalf("Turn 2 injected redundant <system-reminder> when page context did not change: %s", capturedUserMsgs[1])
	}
	if !strings.Contains(capturedUserMsgs[2], "PageKind: vivarium") || !strings.Contains(capturedUserMsgs[2], "ModeLab: true") {
		t.Fatalf("Turn 3 missing updated vivarium ActivePageContext: %s", capturedUserMsgs[2])
	}
	if reps := sess.PrefixGuard().Reports(); len(reps) != 0 {
		t.Fatalf("PrefixEpochGuard reported unexpected prefix drift: %+v", reps)
	}

	// Verify DisplayText on reload is clean (@PBS without <referenced_objects> or <system-reminder>).
	hist, err := LoadHistoryMessages(vault, "s-kv-safe")
	if err != nil {
		t.Fatal(err)
	}
	if hist[0].DisplayText != "Check @PBS" {
		t.Fatalf("expected clean DisplayText %q, got %q", "Check @PBS", hist[0].DisplayText)
	}
}

func TestHarnessInfra_SubagentLiveStreaming_Cancel_And_Transcripts(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// Part A: Live streaming deltas + tool events + persistent JSONL transcript round-trip.
	subModel := &subagentStreamingModel{}
	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, SessionID: "s-sub-live", Model: subModel, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	evCh, unsub := h.Bus.Subscribe(64)
	defer unsub()

	out, err := RunDelegateSubagent(ctx, DelegateConfig{
		VaultRoot:       vault,
		ParentSessionID: "s-sub-live",
		ParentTurnID:    "turn-parent-live",
		TaskTitle:       "Audit exp.asterml replicates",
		Model:           subModel,
		Router:          router,
		Skills:          h.Skills,
		ACI:             h.ACI,
		Agents:          h.Agents,
		Bus:             h.Bus,
		Trace:           h.Trace,
		MaxToolSteps:    4,
		Query:           "audit exp.asterml",
		RegisterCancel:  h.registerSubagentCancel,
	})
	if err != nil {
		t.Fatalf("RunDelegateSubagent failed: %v", err)
	}
	if !strings.Contains(out.Summary, "Verified 100 uL") || out.ToolStepsUsed != 1 || out.InputTokens != 210 || out.OutputTokens != 45 {
		t.Fatalf("unexpected DelegateOutput: %+v", out)
	}

	h.Bus.Close()
	sawThinking, sawText, sawToolStart, sawToolDone, sawComplete := false, false, false, false, false
	for ev := range evCh {
		if ev.Kind != control.EventSubagentProgress || ev.AgentID != out.AgentID {
			continue
		}
		if ev.DeltaReasoning != "" {
			sawThinking = true
		}
		if ev.DeltaText != "" {
			sawText = true
		}
		if ev.StepLabel == "tool:read" && ev.ToolName == "read" {
			sawToolStart = true
		}
		if ev.StepLabel == "tool_done:read" && ev.ToolStepsUsed == 1 {
			sawToolDone = true
		}
		if ev.Done && ev.Text == "completed" && ev.InputTokens == 210 && ev.OutputTokens == 45 {
			sawComplete = true
		}
	}
	if !sawThinking || !sawText || !sawToolStart || !sawToolDone || !sawComplete {
		t.Fatalf("missing live subagent events: thinking=%v text=%v toolStart=%v toolDone=%v complete=%v",
			sawThinking, sawText, sawToolStart, sawToolDone, sawComplete)
	}

	// Verify persisted JSONL transcript and ListSubagentsForSession.
	sessionsDir := filepath.Join(vault, ".asterlab", "sessions")
	trace, err := ReadSubagentTranscript(sessionsDir, "s-sub-live", out.AgentID)
	if err != nil || len(trace) < 4 {
		t.Fatalf("ReadSubagentTranscript failed: len=%d err=%v", len(trace), err)
	}
	summaries, err := ListSubagentsForSession(sessionsDir, "s-sub-live")
	if err != nil || len(summaries) != 1 {
		t.Fatalf("ListSubagentsForSession failed: %+v err=%v", summaries, err)
	}
	if summaries[0].AgentID != out.AgentID || summaries[0].Status != "completed" || !summaries[0].Done || summaries[0].ToolStepsUsed != 1 {
		t.Fatalf("unexpected SubagentSummary: %+v", summaries[0])
	}

	// Part B: Per-subagent CancelSubagent via Session!
	blockCh := make(chan struct{}, 1)
	blockingModel := &subagentStreamingModel{blockCh: blockCh}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault, SessionID: "s-sub-cancel", Model: blockingModel, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	cancelEvCh, cancelUnsub := sess.Harness.Bus.Subscribe(64)
	defer cancelUnsub()

	var capturedAgentID atomic.Value
	doneErr := make(chan error, 1)
	go func() {
		_, derr := RunDelegateSubagent(ctx, DelegateConfig{
			VaultRoot:       vault,
			ParentSessionID: "s-sub-cancel",
			ParentTurnID:    "turn-parent-cancel",
			Model:           blockingModel,
			Bus:             sess.Harness.Bus,
			Query:           "long blocking task",
			RegisterCancel: func(agentID string, cancel context.CancelFunc) func() {
				capturedAgentID.Store(agentID)
				return sess.Harness.registerSubagentCancel(agentID, cancel)
			},
		})
		doneErr <- derr
	}()

	<-blockCh
	aid, _ := capturedAgentID.Load().(string)
	if aid == "" {
		t.Fatal("agentID not registered")
	}
	if !sess.CancelSubagent(aid) {
		t.Fatalf("CancelSubagent(%q) returned false", aid)
	}
	if err := <-doneErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from cancelled subagent, got %v", err)
	}
	// Unknown / already-finished agent returns false.
	if sess.CancelSubagent(aid) {
		t.Fatal("expected CancelSubagent on finished agent to return false")
	}

	sess.Harness.Bus.Close()
	sawSubCancelled := false
	for ev := range cancelEvCh {
		if ev.Kind == control.EventSubagentProgress && ev.AgentID == aid && ev.Done && ev.Cancelled {
			sawSubCancelled = true
		}
	}
	if !sawSubCancelled {
		t.Fatal("expected terminal EventSubagentProgress with Done=true, Cancelled=true")
	}

	cancelSubs, err := ListSubagentsForSession(sessionsDir, "s-sub-cancel")
	if err != nil || len(cancelSubs) != 1 || !cancelSubs[0].Cancelled || cancelSubs[0].Status != "cancelled" {
		t.Fatalf("expected cancelled subagent summary persisted, got %+v err=%v", cancelSubs, err)
	}
}
