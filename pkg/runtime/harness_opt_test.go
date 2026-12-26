package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/model"
)

type rtRoundTripFunc func(*http.Request) (*http.Response, error)

func (f rtRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestPrefixAndToolSchemaByteDeterminism verifies 100% byte-identical SHA-256
// hashes across 50 iterations for BuildStaticPrefixWithACI and wire JSON
// serialization of all 6 minimal primitives across OpenAI, OpenAI Responses,
// and Anthropic dialects (including shuffled tool orders & multi-required schemas).
func TestPrefixAndToolSchemaByteDeterminism(t *testing.T) {
	const iterations = 50
	vault := t.TempDir()

	dialects := []model.Dialect{
		model.DialectOpenAI,
		model.DialectOpenAIResponses,
		model.DialectAnthropic,
	}

	baselinePrefixHash := ""
	baselineByDialect := make(map[model.Dialect]string, len(dialects))

	for i := 0; i < iterations; i++ {
		h, err := NewScientificHarness(context.Background(), HarnessConfig{
			VaultRoot: vault,
			SessionID: "det-session",
		})
		if err != nil {
			t.Fatalf("iter %d NewScientificHarness: %v", i, err)
		}

		prefixSum := sha256.Sum256([]byte(h.Instruction))
		prefixHex := hex.EncodeToString(prefixSum[:])
		if baselinePrefixHash == "" {
			baselinePrefixHash = prefixHex
		} else if prefixHex != baselinePrefixHash {
			t.Fatalf("iter %d L0 static prefix hash drifted: got %s want %s", i, prefixHex, baselinePrefixHash)
		}

		// Collect all 6 tool infos plus a synthetic multi-required tool to stress
		// map-backed Required slice determinism, and rotate order every iteration.
		toolInfos := make([]*schema.ToolInfo, 0, len(h.Tools)+1)
		for _, tl := range h.Tools {
			if tl.Info != nil {
				toolInfos = append(toolInfos, tl.Info)
			}
		}
		toolInfos = append(toolInfos, &schema.ToolInfo{
			Name: "z_multi_req_probe",
			Desc: "determinism probe with multiple required params",
			ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
				"zeta":  {Type: schema.String, Required: true, Desc: "z"},
				"alpha": {Type: schema.String, Required: true, Desc: "a"},
				"mu":    {Type: schema.Integer, Required: true, Desc: "m"},
				"beta":  {Type: schema.Boolean, Required: true, Desc: "b"},
				"opt":   {Type: schema.String, Desc: "optional"},
			}),
		})
		shift := i % len(toolInfos)
		rotated := append(append([]*schema.ToolInfo(nil), toolInfos[shift:]...), toolInfos[:shift]...)

		inputMsgs := []*schema.Message{
			schema.SystemMessage(h.Instruction),
			schema.UserMessage("Design a 96-well CCK-8 assay."),
		}

		for _, d := range dialects {
			ad, err := model.NewAdapter(model.Config{
				Dialect:           d,
				BaseURL:           "https://api.example.test/v1",
				APIKey:            "test-key",
				Model:             "test-model",
				EnablePromptCache: d == model.DialectAnthropic,
				PromptCacheKey:    "det-session-key",
			})
			if err != nil {
				t.Fatalf("iter %d dialect %s NewAdapter: %v", i, d, err)
			}
			boundRaw, err := ad.WithTools(rotated)
			if err != nil {
				t.Fatalf("iter %d dialect %s WithTools: %v", i, d, err)
			}
			bound := boundRaw.(*model.Adapter)
			body, _, err := bound.BuildRequestBody(inputMsgs, true)
			if err != nil {
				t.Fatalf("iter %d dialect %s BuildRequestBody: %v", i, d, err)
			}
			sum := sha256.Sum256(body)
			hHex := hex.EncodeToString(sum[:])
			if prev, ok := baselineByDialect[d]; !ok {
				baselineByDialect[d] = hHex
			} else if hHex != prev {
				t.Fatalf("iter %d dialect %s wire payload drifted!\ngot  %s\nwant %s\nbody=%s", i, d, hHex, prev, string(body))
			}
		}
	}

	t.Logf("Verified 100%% byte-determinism across %d iterations: prefix=%s openai=%s responses=%s anthropic=%s",
		iterations,
		baselinePrefixHash[:12],
		baselineByDialect[model.DialectOpenAI][:12],
		baselineByDialect[model.DialectOpenAIResponses][:12],
		baselineByDialect[model.DialectAnthropic][:12],
	)
}

func TestToolInlineThresholdAndHelpNeverArchived(t *testing.T) {
	// 1. Default inline threshold must be 12 KB.
	if compaction.DefaultToolInlineBytes != 12*1024 {
		t.Fatalf("DefaultToolInlineBytes = %d, want %d", compaction.DefaultToolInlineBytes, 12*1024)
	}

	// Build realistic structured outputs:
	// - 8 KB vivarium JSON (must stay inline!)
	// - 8 KB act() JSON (must stay inline!)
	// - 16 KB help:// response (must NEVER be archived even though > 12 KB!)
	// - 18 KB huge CSV raw read (MUST be archived with bytes= and lines= metadata!)
	vivJSON := `{"uri":"vivarium://cages","cages":[` + strings.Repeat(`{"cage":"C-101","strain":"C57BL/6J","sex":"M"},`, 170) + `{}]}`
	if len(vivJSON) < 7000 || len(vivJSON) > 12*1024 {
		t.Fatalf("unexpected vivJSON len %d", len(vivJSON))
	}
	actJSON := `{"ok":true,"action":"vivarium.plan_batch","items":[` + strings.Repeat(`{"cage":"C-201","males":4},`, 280) + `{}]}`
	if len(actJSON) < 7000 || len(actJSON) > 12*1024 {
		t.Fatalf("unexpected actJSON len %d", len(actJSON))
	}
	helpJSON := `{"uri":"help://cards/vivarium","template":"` + strings.Repeat("x", 15*1024) + `"}`
	hugeCSV := strings.Repeat("well,group,od450,viability_pct,notes\nA1,ctrl,1.234,100.0,ok\n", 320) // > 18 KB

	msgs := []*schema.Message{
		schema.UserMessage("run workflow"),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc-help", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"help://cards/vivarium"}`}},
			{ID: "tc-viv", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vivarium://cages"}`}},
			{ID: "tc-act", Function: schema.FunctionCall{Name: "act", Arguments: `{"action":"vivarium.plan_batch"}`}},
			{ID: "tc-csv", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://big_readout.csv"}`}},
		}),
		{Role: schema.Tool, ToolCallID: "tc-help", ToolName: "read", Content: helpJSON},
		{Role: schema.Tool, ToolCallID: "tc-viv", ToolName: "read", Content: vivJSON},
		{Role: schema.Tool, ToolCallID: "tc-act", ToolName: "act", Content: actJSON},
		{Role: schema.Tool, ToolCallID: "tc-csv", ToolName: "read", Content: hugeCSV},
		// 3 recent tool results so the 4 above are outside KeepLatest=3.
		{Role: schema.Tool, ToolCallID: "tc-r1", ToolName: "read", Content: "recent 1"},
		{Role: schema.Tool, ToolCallID: "tc-r2", ToolName: "read", Content: "recent 2"},
		{Role: schema.Tool, ToolCallID: "tc-r3", ToolName: "read", Content: "recent 3"},
	}

	tmp := t.TempDir()
	res, err := compaction.ClearOldToolOutputs(msgs, compaction.ToolClearConfig{
		KeepLatest:     3,
		ClearedThrough: -1,
		ArchiveFn:      compaction.FileToolArchiver(tmp, "sess-thresh"),
	})
	if err != nil {
		t.Fatalf("ClearOldToolOutputs: %v", err)
	}
	if res.ClearedCount != 1 {
		t.Fatalf("expected exactly 1 huge raw output cleared, got ClearedCount=%d", res.ClearedCount)
	}
	// help:// MUST stay verbatim inline!
	if res.Messages[2].Content != helpJSON {
		t.Fatalf("help:// response was archived/mutated: %q", res.Messages[2].Content[:min(120, len(res.Messages[2].Content))])
	}
	// 8 KB vivarium JSON MUST stay verbatim inline!
	if res.Messages[3].Content != vivJSON {
		t.Fatalf("8 KB vivarium response was archived/mutated")
	}
	// 8 KB act() JSON MUST stay verbatim inline!
	if res.Messages[4].Content != actJSON {
		t.Fatalf("8 KB act() response was archived/mutated")
	}
	// 18 KB huge CSV MUST be offloaded with bytes= and lines= metadata!
	offloaded := res.Messages[5].Content
	if !strings.Contains(offloaded, "[Archived tool output:") || !strings.Contains(offloaded, "bytes=") || !strings.Contains(offloaded, "lines=") {
		t.Fatalf("huge CSV offload missing expected bytes/lines metadata: %q", offloaded)
	}
}

func TestSubTurnAssistantTextConcatenationBoundary(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		name := "generate"
		if streaming {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			vault, _, doc, gate, router := setupRuntimeEnv(t)
			ctx := context.Background()

			llm := &hookScriptModel{
				handler: func(step int, _ []*schema.Message) *schema.Message {
					if step == 0 {
						return schema.AssistantMessage("我注意到上次数据不完整，现重新拉取。", []schema.ToolCall{
							{ID: "tc-1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"help://uris"}`}},
						})
					}
					return schema.AssistantMessage("## 排查结果\n所有笼位数据已核实。", nil)
				},
			}

			sess, err := OpenSession(ctx, SessionConfig{
				VaultRoot:       vault,
				SessionID:       "s-subturn-" + name,
				DocID:           "exp-01",
				Goal:            "subturn concat",
				Model:           llm,
				Doc:             doc,
				Gate:            gate,
				Router:          router,
				EnableStreaming: streaming,
			})
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}
			defer sess.Close()

			evCh, unsub := sess.Harness.Bus.Subscribe(64)
			defer unsub()
			var deltas []string
			done := make(chan struct{})
			go func() {
				defer close(done)
				for ev := range evCh {
					if ev.Kind == control.EventTextDelta {
						deltas = append(deltas, ev.Text)
					}
				}
			}()

			res, err := sess.Send(ctx, "请排查日程冲突", "")
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			unsub()
			<-done

			want := "我注意到上次数据不完整，现重新拉取。\n\n## 排查结果\n所有笼位数据已核实。"
			if res.Text != want {
				t.Fatalf("sub-turn text mismatch:\ngot:  %q\nwant: %q", res.Text, want)
			}
			if gotStream := strings.Join(deltas, ""); gotStream != want {
				t.Fatalf("streamed EventTextDelta reassembly mismatch:\ngot:  %q\nwant: %q", gotStream, want)
			}
		})
	}
}

func TestStaleSystemReminderPruningAcrossMultiTurnAndCompaction(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	var capturedTurns [][]*schema.Message
	llm := &hookScriptModel{
		handler: func(_ int, msgs []*schema.Message) *schema.Message {
			snap := make([]*schema.Message, len(msgs))
			for i, m := range msgs {
				if m != nil {
					cp := *m
					snap[i] = &cp
				}
			}
			capturedTurns = append(capturedTurns, snap)
			return schema.AssistantMessage("已记录当前步骤参数。", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:                vault,
		SessionID:                "s-append-pin-rem",
		DocID:                    "exp-01",
		Goal:                     "append-only reminder pinning",
		Model:                    llm,
		Doc:                      doc,
		Gate:                     gate,
		Router:                   router,
		MaxMessagesBeforeCompact: 7,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	// Turn 1: initial turn -> pins <system-reminder> for step-1.
	if _, err := sess.Send(ctx, "Turn 1: check step 1 with 100 uL PBS.", "step-1"); err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	// Turn 2: identical focus/state -> MUST NOT repeat <system-reminder>, AND Turn 1's wire bytes MUST NOT mutate!
	if _, err := sess.Send(ctx, "Turn 2: follow up on same step.", "step-1"); err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}
	// Turn 3: state changed (step-2) -> pins new <system-reminder>, AND Turns 1 & 2 wire bytes MUST remain byte-identical!
	if _, err := sess.Send(ctx, "Turn 3: switch to step 2.", "step-2"); err != nil {
		t.Fatalf("turn 3 failed: %v", err)
	}
	// Turn 4 & 5: trigger compaction (MaxMessagesBeforeCompact=7) -> post-compaction pins fresh reminder cleanly.
	if _, err := sess.Send(ctx, "Turn 4: confirm step 2.", "step-2"); err != nil {
		t.Fatalf("turn 4 failed: %v", err)
	}
	res5, err := sess.Send(ctx, "Turn 5: finalize step 3.", "step-3")
	if err != nil {
		t.Fatalf("turn 5 failed: %v", err)
	}
	if !res5.Compacted {
		t.Fatalf("expected turn 5 to trigger compaction")
	}

	if len(capturedTurns) != 5 {
		t.Fatalf("expected 5 turns captured, got %d", len(capturedTurns))
	}
	l0Baseline := capturedTurns[0][0].Content
	for ti, msgs := range capturedTurns {
		if msgs[0].Role != schema.System || msgs[0].Content != l0Baseline {
			t.Fatalf("turn %d busted L0 cold prefix!", ti+1)
		}
	}

	// Turn 1 user msg pinned reminder.
	t1User := capturedTurns[0][1].Content
	if !strings.Contains(t1User, "<system-reminder>") || !strings.Contains(t1User, "step-1") {
		t.Fatalf("turn 1 user msg missing initial pinned reminder: %q", t1User)
	}
	// Turn 2: Turn 1 user msg MUST be 100% byte-identical; Turn 2 user msg has NO duplicate reminder.
	if capturedTurns[1][1].Content != t1User {
		t.Fatalf("turn 2 mutated turn 1 wire bytes (KV-cache bust!):\nwant: %q\ngot:  %q", t1User, capturedTurns[1][1].Content)
	}
	t2User := capturedTurns[1][3].Content
	if strings.Contains(t2User, "<system-reminder>") {
		t.Fatalf("turn 2 with unchanged state should not append duplicate reminder: %q", t2User)
	}
	// Turn 3: Turns 1 & 2 MUST still be 100% byte-identical; Turn 3 pins updated step-2 reminder.
	if capturedTurns[2][1].Content != t1User || capturedTurns[2][3].Content != t2User {
		t.Fatalf("turn 3 mutated prior turn wire bytes!")
	}
	t3User := capturedTurns[2][5].Content
	if !strings.Contains(t3User, "<system-reminder>") || !strings.Contains(t3User, "step-2") {
		t.Fatalf("turn 3 with changed state missing updated reminder: %q", t3User)
	}
	// Zero unsanctioned prefix drift reports across the entire session!
	for _, rep := range sess.PrefixGuard().Reports() {
		if rep.Reason == "prefix_drift" {
			t.Fatalf("unexpected prefix_drift report during append-only session: %+v", rep)
		}
	}
	// Turn 5 (post-compaction) must pin fresh reminder on latest user turn.
	lastT5 := capturedTurns[4][len(capturedTurns[4])-1]
	if !strings.Contains(lastT5.Content, "<system-reminder>") || !strings.Contains(lastT5.Content, "step-3") {
		t.Fatalf("post-compaction turn 5 missing fresh reminder: %q", lastT5.Content)
	}
}

func TestOpenCodePromptCacheKeyAffinityBothDialects(t *testing.T) {
	for _, dialect := range []model.Dialect{model.DialectOpenAI, model.DialectOpenAIResponses} {
		t.Run(string(dialect), func(t *testing.T) {
			var seenHeader []string
			var seenBodyKey []string

			client := &http.Client{
				Transport: rtRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					seenHeader = append(seenHeader, r.Header.Get("x-opencode-session"))
					raw, _ := io.ReadAll(r.Body)
					var payload map[string]any
					_ = json.Unmarshal(raw, &payload)
					if k, ok := payload["prompt_cache_key"].(string); ok {
						seenBodyKey = append(seenBodyKey, k)
					} else {
						seenBodyKey = append(seenBodyKey, "")
					}
					respBody := `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`
					if dialect == model.DialectOpenAIResponses {
						respBody = `{"model":"muse-ember-1.1","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(respBody)),
					}, nil
				}),
			}

			ad, err := model.NewAdapter(model.Config{
				Dialect:        dialect,
				BaseURL:        model.OpenCodeGoDefaultBaseURL,
				APIKey:         "oc-test-key",
				Model:          "test-model",
				PromptCacheKey: "sess-affinity-42",
				HTTPClient:     client,
			})
			if err != nil {
				t.Fatalf("NewAdapter: %v", err)
			}
			bound, err := ad.WithTools([]*schema.ToolInfo{{Name: "read", Desc: "read uri"}})
			if err != nil {
				t.Fatalf("WithTools: %v", err)
			}
			for sub := 0; sub < 3; sub++ {
				if _, err := bound.Generate(context.Background(), []*schema.Message{schema.UserMessage(fmt.Sprintf("subturn %d", sub))}); err != nil {
					t.Fatalf("subturn %d Generate: %v", sub, err)
				}
			}
			if len(seenHeader) != 3 || len(seenBodyKey) != 3 {
				t.Fatalf("expected 3 requests, got headers=%v keys=%v", seenHeader, seenBodyKey)
			}
			for i := 0; i < 3; i++ {
				if seenHeader[i] != "sess-affinity-42" {
					t.Errorf("subturn %d x-opencode-session = %q, want sess-affinity-42", i, seenHeader[i])
				}
				if seenBodyKey[i] != "sess-affinity-42" {
					t.Errorf("subturn %d prompt_cache_key = %q, want sess-affinity-42", i, seenBodyKey[i])
				}
			}
		})
	}
}

func TestActCfgSetSecretBlocked(t *testing.T) {
	ws := &fakeActionWorkspaceHost{}
	actTool := buildActTool(ws)
	ctx := context.Background()

	cases := []string{
		`{"action":"cfg.set","target":"cfg://api_key","params":{"value":"sk-live-secret"}}`,
		`{"action":"cfg.set","target":"cfg://settings","params":{"key":"openai_token","value":"tok-123"}}`,
		`{"action":"cfg.set","target":"cfg://settings","params":{"api_key":"sk-live-secret"}}`,
	}
	for _, args := range cases {
		if _, err := actTool.PrepareWrite(ctx, "c-sec", args); err == nil || !strings.Contains(err.Error(), "SECURITY_BLOCKED") {
			t.Errorf("args=%s: expected SECURITY_BLOCKED error, got %v", args, err)
		}
	}
	if len(ws.preparedReqs) != 0 {
		t.Fatalf("blocked cfg.set calls must never reach host, got %d", len(ws.preparedReqs))
	}

	// Non-secret cfg.set still works normally (suspending for approval).
	pw, err := actTool.PrepareWrite(ctx, "c-ok", `{"action":"cfg.set","target":"cfg://settings","params":{"key":"theme","value":"paper"}}`)
	if err != nil || pw == nil {
		t.Fatalf("non-secret cfg.set should prepare cleanly, got pw=%+v err=%v", pw, err)
	}
}

type scriptedErrModel struct {
	step    int
	handler func(step int, msgs []*schema.Message) (*schema.Message, error)
}

func (m *scriptedErrModel) Generate(_ context.Context, input []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	s := m.step
	m.step++
	return m.handler(s, input)
}

func (m *scriptedErrModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	r, w := schema.Pipe[*schema.Message](4)
	go func() {
		defer w.Close()
		w.Send(msg, nil)
	}()
	return r, nil
}

func (m *scriptedErrModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func TestAnthropicStreamUsagePreservesPromptTokensAcrossMessageDelta(t *testing.T) {
	sse := strings.Join([]string{
		"event: message_start",
		`data: {"type":"message_start","message":{"usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":2000,"cache_creation_input_tokens":500}}}`,
		"",
		"event: content_block_delta",
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Anthropic cached ok"}}`,
		"",
		"event: message_delta",
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":40}}`,
		"",
		"",
	}, "\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse)
	}))
	defer srv.Close()

	ad, err := model.NewAdapter(model.Config{
		Dialect:           model.DialectAnthropic,
		BaseURL:           srv.URL + "/v1",
		Model:             "claude-sonnet-4-5",
		EnablePromptCache: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	sess, err := OpenSession(context.Background(), SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-anth-usage",
		DocID:           "exp-01",
		Model:           ad,
		Doc:             doc,
		Gate:            gate,
		Router:          router,
		EnableStreaming: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	res, err := sess.Send(context.Background(), "check usage", "")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if res.InputTokens != 2510 || res.CachedTokens != 2000 || res.CacheWriteTokens != 500 || res.OutputTokens != 40 {
		t.Fatalf("unexpected Anthropic streaming usage: in=%d cached=%d write=%d out=%d (want 2510/2000/500/40)",
			res.InputTokens, res.CachedTokens, res.CacheWriteTokens, res.OutputTokens)
	}
	if res.FinishReason != "end_turn" {
		t.Fatalf("FinishReason=%q want end_turn", res.FinishReason)
	}
}

func TestPrefixEpochGuardAndCacheInvalidationTelemetry(t *testing.T) {
	// 1. Unit check PrefixEpochGuard drift detection & sanctioned AdvanceEpoch.
	g := NewPrefixEpochGuard()
	m1 := []*schema.Message{schema.SystemMessage("L0"), schema.UserMessage("turn 1")}
	if rep, drift := g.CheckPrefix("L0", m1); drift || rep != nil {
		t.Fatalf("initial call should not drift: %+v", rep)
	}
	// Mutating msg[1] without AdvanceEpoch must flag prefix_drift!
	m1Mutated := []*schema.Message{schema.SystemMessage("L0"), schema.UserMessage("turn 1 REWRITTEN"), schema.UserMessage("turn 2")}
	if rep, drift := g.CheckPrefix("L0", m1Mutated); !drift || rep == nil || rep.Reason != "prefix_drift" || rep.DriftIndex != 1 {
		t.Fatalf("expected prefix_drift at index 1, got drift=%v rep=%+v", drift, rep)
	}
	// Sanctioned AdvanceEpoch suppresses drift on intentional compaction.
	g.AdvanceEpoch("compaction")
	if rep, drift := g.CheckPrefix("L0", []*schema.Message{schema.SystemMessage("L0"), schema.SystemMessage("summary")}); drift || rep != nil {
		t.Fatalf("sanctioned epoch advance should not flag drift: %+v", rep)
	}

	// 2. Live Session warm->cold cache drop emits EventCacheInvalidated on EventBus.
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	llm := &scriptedErrModel{
		handler: func(step int, _ []*schema.Message) (*schema.Message, error) {
			msg := schema.AssistantMessage(fmt.Sprintf("reply %d", step), nil)
			if step == 0 {
				msg.ResponseMeta = &schema.ResponseMeta{
					FinishReason: "stop",
					Usage: &schema.TokenUsage{
						PromptTokens:       5000,
						CompletionTokens:   20,
						PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 4096, CacheWriteTokens: 0},
					},
				}
			} else {
				// Warm->cold drop: prev.Cached(4096) >= 2048, cur.Cached(512)*2 < 4096, cur.CacheWrite(3500) > 0.
				msg.ResponseMeta = &schema.ResponseMeta{
					FinishReason: "stop",
					Usage: &schema.TokenUsage{
						PromptTokens:       5200,
						CompletionTokens:   20,
						PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: 512, CacheWriteTokens: 3500},
					},
				}
			}
			return msg, nil
		},
	}
	sess, err := OpenSession(context.Background(), SessionConfig{
		VaultRoot: vault,
		SessionID: "s-cache-bust",
		DocID:     "exp-01",
		Model:     llm,
		Doc:       doc,
		Gate:      gate,
		Router:    router,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()
	var cacheEvents []control.HarnessEvent
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range evCh {
			if ev.Kind == EventCacheInvalidated {
				cacheEvents = append(cacheEvents, ev)
			}
		}
	}()

	if _, err := sess.Send(context.Background(), "turn 1", "step-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Send(context.Background(), "turn 2", "step-1"); err != nil {
		t.Fatal(err)
	}
	unsub()
	<-done

	if len(cacheEvents) != 1 || cacheEvents[0].Error != "warm_to_cold_drop" {
		t.Fatalf("expected 1 EventCacheInvalidated(warm_to_cold_drop), got %+v", cacheEvents)
	}
}

func TestFinishReasonLengthBelowAndAboveThreshold(t *testing.T) {
	t.Run("below_threshold_keeps_partial_and_adds_note", func(t *testing.T) {
		vault, _, doc, gate, router := setupRuntimeEnv(t)
		llm := &scriptedErrModel{
			handler: func(_ int, _ []*schema.Message) (*schema.Message, error) {
				msg := schema.AssistantMessage("Partial calculation result: stock = 10 mg/mL", nil)
				msg.ResponseMeta = &schema.ResponseMeta{
					FinishReason: "length",
					Usage:        &schema.TokenUsage{PromptTokens: 200, CompletionTokens: 1024},
				}
				return msg, nil
			},
		}
		prof := model.DefaultProfile(model.DialectOpenAI, "gpt-5")
		sess, err := OpenSession(context.Background(), SessionConfig{
			VaultRoot:    vault,
			SessionID:    "s-len-below",
			DocID:        "exp-01",
			Model:        llm,
			ModelProfile: &prof,
			Doc:          doc,
			Gate:         gate,
			Router:       router,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()

		res, err := sess.Send(context.Background(), "write detailed protocol", "")
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if res.Compacted {
			t.Fatalf("below-threshold length finish should not compact")
		}
		if !strings.Contains(res.Text, "Partial calculation result") || !strings.Contains(res.Text, "Output truncated") {
			t.Fatalf("expected partial text + truncation note, got %q", res.Text)
		}
	})

	t.Run("above_threshold_strips_compacts_and_retries", func(t *testing.T) {
		vault, _, doc, gate, router := setupRuntimeEnv(t)
		llm := &scriptedErrModel{
			handler: func(step int, _ []*schema.Message) (*schema.Message, error) {
				if step < 2 {
					return schema.AssistantMessage(fmt.Sprintf("prior answer %d", step), nil), nil
				}
				if step == 2 {
					msg := schema.AssistantMessage("Truncated garbage...", nil)
					msg.ResponseMeta = &schema.ResponseMeta{
						FinishReason: "max_tokens",
						Usage:        &schema.TokenUsage{PromptTokens: 9000, CompletionTokens: 100},
					}
					return msg, nil
				}
				msg := schema.AssistantMessage("Recovered clean answer after compaction.", nil)
				msg.ResponseMeta = &schema.ResponseMeta{
					FinishReason: "end_turn",
					Usage:        &schema.TokenUsage{PromptTokens: 1200, CompletionTokens: 25},
				}
				return msg, nil
			},
		}
		prof := model.ModelProfile{Name: "tight-window", ContextWindow: 10000, CompactThresholdRatio: 0.70}
		sess, err := OpenSession(context.Background(), SessionConfig{
			VaultRoot:                vault,
			SessionID:                "s-len-above",
			DocID:                    "exp-01",
			Model:                    llm,
			ModelProfile:             &prof,
			Doc:                      doc,
			Gate:                     gate,
			Router:                   router,
			MaxMessagesBeforeCompact: 50,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()

		if _, err := sess.Send(context.Background(), "prior turn 1 with 10 mg/mL stock", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Send(context.Background(), "prior turn 2 with 6 samples", ""); err != nil {
			t.Fatal(err)
		}
		res, err := sess.Send(context.Background(), "run long analysis with 25 uM compound", "")
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if !res.Compacted {
			t.Fatalf("expected above-threshold length finish to trigger forced compaction")
		}
		if res.Text != "Recovered clean answer after compaction." {
			t.Fatalf("expected clean retried answer (truncated text stripped), got %q", res.Text)
		}
	})
}

func TestHTTP400ContextOverflowTriggersForcedCompactionAndRetry(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	var calls int
	llm := &scriptedErrModel{
		handler: func(step int, msgs []*schema.Message) (*schema.Message, error) {
			calls++
			if step < 2 {
				return schema.AssistantMessage(fmt.Sprintf("seed reply %d", step), nil), nil
			}
			if step == 2 {
				return nil, &model.APIError{
					StatusCode: 400,
					Body:       `{"error":{"type":"invalid_request_error","message":"prompt is too long: 210000 tokens > 200000 maximum"}}`,
				}
			}
			hasDigest := false
			for _, m := range msgs {
				if m != nil && strings.Contains(m.Content, "[Compacted Scientific State Digest]") {
					hasDigest = true
					break
				}
			}
			if !hasDigest {
				return nil, errors.New("expected compacted digest on overflow retry")
			}
			return schema.AssistantMessage("Recovered cleanly after HTTP 400 overflow.", nil), nil
		},
	}

	sess, err := OpenSession(context.Background(), SessionConfig{
		VaultRoot:                vault,
		SessionID:                "s-overflow-400",
		DocID:                    "exp-01",
		Model:                    llm,
		Doc:                      doc,
		Gate:                     gate,
		Router:                   router,
		MaxMessagesBeforeCompact: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Send(context.Background(), "Seed turn 1 with 50 ug/mL stock.", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Send(context.Background(), "Seed turn 2 with 12 samples.", ""); err != nil {
		t.Fatal(err)
	}
	res, err := sess.Send(context.Background(), "Trigger overflow turn.", "")
	if err != nil {
		t.Fatalf("overflow recovery failed: %v", err)
	}
	if !res.Compacted || res.Text != "Recovered cleanly after HTTP 400 overflow." {
		t.Fatalf("unexpected overflow recovery result: compacted=%v text=%q", res.Compacted, res.Text)
	}
	if calls != 4 {
		t.Fatalf("expected 4 total model calls (2 seeds + 1 overflow + 1 retry), got %d", calls)
	}
}

func TestSessionWiredCompactionCascadeWithSummarizerModel(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	var handoffCalls int
	summarizer := &scriptedErrModel{
		handler: func(_ int, input []*schema.Message) (*schema.Message, error) {
			handoffCalls++
			if !strings.Contains(input[0].Content, "## Active work") {
				return nil, errors.New("missing BuildScientificHandoffPrompt")
			}
			return schema.AssistantMessage("## Active work\nContinue plate_main_1.\n## Constraints\nKeep 100 uL PBS.\n## Decisions\n- confirmed\n## Context\nDOI 10.1038/s41586-024-07123-4.", nil), nil
		},
	}
	mainLLM := &hookScriptModel{
		handler: func(_ int, _ []*schema.Message) *schema.Message {
			return schema.AssistantMessage("ok", nil)
		},
	}
	sess, err := OpenSession(context.Background(), SessionConfig{
		VaultRoot:                vault,
		SessionID:                "s-cascade",
		DocID:                    "exp-01",
		Model:                    mainLLM,
		SummarizerModel:          summarizer,
		Doc:                      doc,
		Gate:                     gate,
		Router:                   router,
		MaxMessagesBeforeCompact: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Send(context.Background(), "Check DOI 10.1038/s41586-024-07123-4 with 100 uL PBS on plate_main_1.", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Send(context.Background(), "Second turn.", ""); err != nil {
		t.Fatal(err)
	}
	res, err := sess.Send(context.Background(), "Third turn triggers compaction cascade.", "")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Compacted || handoffCalls == 0 {
		t.Fatalf("expected LLM compaction cascade to run: compacted=%v handoffCalls=%d", res.Compacted, handoffCalls)
	}
}
