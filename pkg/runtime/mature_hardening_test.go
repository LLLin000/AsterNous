package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestStrictEditValidation_ZeroSilentDeletionAndUnknownKeys(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "strict.md")
	initial := "---\nasterml: \"2.1\"\nkind: experiment\nid: exp-strict\ntitle: Strict Edit Test\n---\n\n# Day 1\nIncubate at 37 C for 30 min.\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	router := source.NewRouter(source.RouterConfig{VaultRoot: vault})
	coreHost := astercorehost.NewHost(doc, gate)
	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot:     vault,
		SessionID:     "s-strict-edit",
		Model:         &hookScriptModel{},
		Host:          coreHost,
		Doc:           doc,
		Gate:          gate,
		Router:        router,
		ApprovalMode:  ApprovalAskEveryTime,
		AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var editTool LoopTool
	for _, tl := range h.Tools {
		if tl.Name == "edit" {
			editTool = tl
			break
		}
	}

	rejectCases := []struct {
		name     string
		argsJSON string
		wantSub  string
	}{
		{
			name:     "unknown_key_new_string_in_edits",
			argsJSON: `{"uri":"asterml://current","edits":[{"old_text":"30 min","new_string":"60 min"}]}`,
			wantSub:  `unknown field "new_string" in edits[0]`,
		},
		{
			name:     "unknown_key_content_in_edits",
			argsJSON: `{"uri":"asterml://current","edits":[{"old_text":"30 min","content":"60 min"}]}`,
			wantSub:  `unknown field "content" in edits[0]`,
		},
		{
			name:     "missing_new_text_zero_silent_deletion",
			argsJSON: `{"uri":"asterml://current","edits":[{"old_text":"30 min"}]}`,
			wantSub:  `missing required field "new_text" in edits[0]`,
		},
		{
			name:     "null_new_text_rejected",
			argsJSON: `{"uri":"asterml://current","edits":[{"old_text":"30 min","new_text":null}]}`,
			wantSub:  `must be a string, not null`,
		},
		{
			name:     "top_level_missing_new_text",
			argsJSON: `{"uri":"asterml://current","old_text":"30 min"}`,
			wantSub:  `missing required field "new_text"`,
		},
		{
			name:     "top_level_unknown_key",
			argsJSON: `{"uri":"asterml://current","old_text":"30 min","new_string":"60 min"}`,
			wantSub:  `unknown field "new_string"`,
		},
		{
			name:     "noop_edit_identical_strings",
			argsJSON: `{"uri":"asterml://current","edits":[{"old_text":"30 min","new_text":"30 min"}]}`,
			wantSub:  `NO_OP_EDIT`,
		},
	}

	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := editTool.PrepareWrite(ctx, "c-"+tc.name, tc.argsJSON)
			if err == nil {
				t.Fatalf("expected error for %s, got nil (file would have been silently mutated/deleted!)", tc.argsJSON)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}

	// Verify document was completely untouched by all rejected edits.
	rawAfterReject, _ := os.ReadFile(docPath)
	if string(rawAfterReject) != initial {
		t.Fatalf("document mutated despite rejected edits:\n%s", string(rawAfterReject))
	}

	// Explicit deletion ("new_text": "" AND "delete": true) MUST succeed cleanly.
	pwDel, err := editTool.PrepareWrite(ctx, "c-del-explicit", `{"uri":"asterml://current","edits":[{"old_text":" for 30 min","new_text":""}]}`)
	if err != nil {
		t.Fatalf("explicit new_text:\"\" delete failed: %v", err)
	}
	if !strings.Contains(pwDel.DiffPreview, "-Incubate at 37 C for 30 min.") || !strings.Contains(pwDel.DiffPreview, "+Incubate at 37 C.") {
		t.Fatalf("unexpected explicit delete diff:\n%s", pwDel.DiffPreview)
	}

	pwDelFlag, err := editTool.PrepareWrite(ctx, "c-del-flag", `{"uri":"asterml://current","edits":[{"old_text":" for 30 min","delete":true}]}`)
	if err != nil {
		t.Fatalf("explicit delete:true failed: %v", err)
	}
	if !strings.Contains(pwDelFlag.DiffPreview, "+Incubate at 37 C.") {
		t.Fatalf("unexpected delete:true diff:\n%s", pwDelFlag.DiffPreview)
	}
}

type wrapUpCaptureModel struct {
	calls           int
	seenToolChoices []schema.ToolChoice
	seenInputs      [][]*schema.Message
	responses       []*schema.Message
	onCall          func(callIdx int)
}

func (m *wrapUpCaptureModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *wrapUpCaptureModel) Generate(_ context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	idx := m.calls
	m.calls++
	common := einomodel.GetCommonOptions(nil, opts...)
	var tc schema.ToolChoice
	if common.ToolChoice != nil {
		tc = *common.ToolChoice
	}
	m.seenToolChoices = append(m.seenToolChoices, tc)
	m.seenInputs = append(m.seenInputs, cloneMessages(input))
	if m.onCall != nil {
		m.onCall(idx)
	}
	if idx < len(m.responses) {
		return m.responses[idx], nil
	}
	return schema.AssistantMessage("Wrapped up final scientific answer from completed steps.", nil), nil
}

func (m *wrapUpCaptureModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](2)
	go func() {
		defer sw.Close()
		sw.Send(msg, nil)
	}()
	return sr, nil
}

func TestGracefulBudgetExhaustionWrapUp_ZeroBudgetErrorStorms(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()

	cm := &wrapUpCaptureModel{
		responses: []*schema.Message{
			{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					{ID: "tc-1", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"runtime":"js","code":"2 + 2"}`}},
				},
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 4000, CompletionTokens: 500}},
			},
			{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					{ID: "tc-2", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"runtime":"js","code":"3 * 7"}`}},
				},
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 6000, CompletionTokens: 400}},
			},
			{
				Role:         schema.Assistant,
				Content:      "汇总已完成计算：2+2=4，3×7=21（达到单回合步骤上限，其余项目已标注待续）。",
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 7000, CompletionTokens: 300}},
			},
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-budget-wrapup",
		Model:           cm,
		EnableStreaming: true,
		MaxToolSteps:    2,
		EvalPolicy:      EvalPolicy{MobileMode: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(128)
	defer unsub()

	res, err := sess.SendContent(ctx, "执行两步科学计算并总结", nil, "")
	if err != nil {
		t.Fatalf("SendContent failed: %v", err)
	}
	if !strings.Contains(res.Text, "2+2=4") || !strings.Contains(res.Text, "3×7=21") {
		t.Fatalf("expected final wrap-up answer, got %q", res.Text)
	}
	if cm.calls != 3 {
		t.Fatalf("expected exactly 3 model calls (2 tool steps + 1 forced wrap-up), got %d", cm.calls)
	}
	if cm.seenToolChoices[2] != schema.ToolChoiceForbidden {
		t.Fatalf("expected 3rd (wrap-up) call to pass ToolChoiceForbidden, got %q", cm.seenToolChoices[2])
	}
	// Verify synthetic wrap-up reminder was injected on the wrap-up call AND both tool outputs survived intact.
	wrapInput := cm.seenInputs[2]
	foundReminder := false
	foundStep2Result := false
	for _, msg := range wrapInput {
		if msg == nil {
			continue
		}
		if strings.Contains(msg.Content, "Step budget reached. Tools are now disabled for this turn.") {
			foundReminder = true
		}
		if msg.Role == schema.Tool && strings.Contains(msg.Content, "21") {
			foundStep2Result = true
		}
		if strings.Contains(msg.Content, "BUDGET_EXCEEDED") || strings.Contains(msg.Content, "tool step budget exceeded") {
			t.Fatalf("unexpected BUDGET_EXCEEDED error leaked into wrap-up context: %q", msg.Content)
		}
	}
	if !foundReminder {
		t.Fatal("expected synthetic budget wrap-up <system-reminder> in wrap-up call input")
	}
	if !foundStep2Result {
		t.Fatal("expected step 2 completed tool output (21) preserved intact for wrap-up call")
	}

	// Verify active context occupancy (last step: 7000+300=7300) vs cumulative billing (4000+6000+7000=17000).
	if res.InputTokens != 17000 || res.OutputTokens != 1200 {
		t.Fatalf("expected cumulative billing InputTokens=17000 OutputTokens=1200, got in=%d out=%d", res.InputTokens, res.OutputTokens)
	}
	if res.ActiveContextTokens != 7300 {
		t.Fatalf("expected ActiveContextTokens=7300 (latest step only, not cumulative!), got %d", res.ActiveContextTokens)
	}

	// Verify EventBus received EventContextUsage per step and ZERO BUDGET_EXCEEDED errors.
	sess.Harness.Bus.Close()
	var ctxUsages []int
	for ev := range evCh {
		if ev.Kind == control.EventContextUsage {
			ctxUsages = append(ctxUsages, ev.ContextTokens)
		}
		if strings.Contains(ev.Error, "BUDGET_EXCEEDED") || strings.Contains(ev.ToolOutput, "BUDGET_EXCEEDED") {
			t.Fatalf("unexpected BUDGET_EXCEEDED event on bus: %+v", ev)
		}
	}
	if len(ctxUsages) != 3 || ctxUsages[0] != 4500 || ctxUsages[1] != 6400 || ctxUsages[2] != 7300 {
		t.Fatalf("expected EventContextUsage sequence [4500 6400 7300], got %v", ctxUsages)
	}
}

func TestAdapter_ToolChoiceForbiddenWirePortabilityAcrossAll4Dialects(t *testing.T) {
	tools := []*schema.ToolInfo{
		{Name: "read", Desc: "read workspace"},
	}
	plainMsgs := []*schema.Message{
		schema.SystemMessage("sys"),
		schema.UserMessage("hello"),
	}
	toolHistMsgs := []*schema.Message{
		schema.SystemMessage("sys"),
		schema.UserMessage("hello"),
		schema.AssistantMessage("", []schema.ToolCall{{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}}}),
		{Role: schema.Tool, ToolCallID: "c1", ToolName: "read", Content: `{"ok":true}`},
		schema.UserMessage(budgetWrapUpReminder),
	}
	opts := []einomodel.Option{einomodel.WithToolChoice(schema.ToolChoiceForbidden)}

	// 1. OpenAI Chat: omits tools & tool_choice completely (portable across supportsNoneToolChoice=false).
	aOAI, err := model.NewAdapter(model.Config{Dialect: model.DialectOpenAI, BaseURL: "https://api.openai.com/v1", APIKey: "k", Model: "gpt-4.1"})
	if err != nil {
		t.Fatal(err)
	}
	bmOAI, _ := aOAI.WithTools(tools)
	bodyOAI, _, err := bmOAI.(*model.Adapter).BuildRequestBodyWithOpts(toolHistMsgs, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mOAI map[string]any
	_ = json.Unmarshal(bodyOAI, &mOAI)
	if _, hasTools := mOAI["tools"]; hasTools {
		t.Fatalf("OpenAI Chat must omit tools when ToolChoiceForbidden, got %s", string(bodyOAI))
	}
	if _, hasTC := mOAI["tool_choice"]; hasTC {
		t.Fatalf("OpenAI Chat must omit tool_choice when ToolChoiceForbidden, got %s", string(bodyOAI))
	}

	// 2. OpenAI Responses: omits tools & tool_choice completely under ToolChoiceForbidden
	// (portable across relays like OpenCode Go / muse-ember-1.1 that reject tool_choice:"none").
	aResp, _ := model.NewAdapter(model.Config{Dialect: model.DialectOpenAIResponses, BaseURL: "https://api.openai.com/v1", APIKey: "k", Model: "gpt-5"})
	bmResp, _ := aResp.WithTools(tools)
	bodyResp, _, err := bmResp.(*model.Adapter).BuildRequestBodyWithOpts(toolHistMsgs, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mResp map[string]any
	_ = json.Unmarshal(bodyResp, &mResp)
	if _, hasTools := mResp["tools"]; hasTools {
		t.Fatalf("OpenAI Responses must omit tools when ToolChoiceForbidden, got %s", string(bodyResp))
	}
	if _, hasTC := mResp["tool_choice"]; hasTC {
		t.Fatalf("OpenAI Responses must omit tool_choice when ToolChoiceForbidden, got %s", string(bodyResp))
	}
	bodyRespPlain, _, err := bmResp.(*model.Adapter).BuildRequestBodyWithOpts(plainMsgs, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mRespPlain map[string]any
	_ = json.Unmarshal(bodyRespPlain, &mRespPlain)
	if _, hasTools := mRespPlain["tools"]; hasTools {
		t.Fatalf("OpenAI Responses without tool history must omit tools, got %s", string(bodyRespPlain))
	}
	if _, hasTC := mRespPlain["tool_choice"]; hasTC {
		t.Fatalf("OpenAI Responses without tool history must omit tool_choice, got %s", string(bodyRespPlain))
	}

	// 3. Anthropic: with tool history keeps tools + tool_choice={"type":"none"}; without tool history omits tools.
	// Also verify tool_result + budgetWrapUpReminder are coalesced into a single user turn (never consecutive role:"user").
	aAnth, _ := model.NewAdapter(model.Config{Dialect: model.DialectAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "k", Model: "claude-sonnet-4-5"})
	bmAnth, _ := aAnth.WithTools(tools)
	bodyAnthHist, _, err := bmAnth.(*model.Adapter).BuildRequestBodyWithOpts(toolHistMsgs, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mAnthHist map[string]any
	_ = json.Unmarshal(bodyAnthHist, &mAnthHist)
	tcObj, _ := mAnthHist["tool_choice"].(map[string]any)
	if tcObj["type"] != "none" || mAnthHist["tools"] == nil {
		t.Fatalf("Anthropic with tool_use history must send tools + tool_choice={type:none}, got %s", string(bodyAnthHist))
	}
	if anthArr, ok := mAnthHist["messages"].([]any); !ok || len(anthArr) != 3 {
		t.Fatalf("Anthropic must coalesce [tool, user] into 3 alternating messages, got %s", string(bodyAnthHist))
	}
	bodyAnthPlain, _, _ := bmAnth.(*model.Adapter).BuildRequestBodyWithOpts(plainMsgs, opts, true)
	var mAnthPlain map[string]any
	_ = json.Unmarshal(bodyAnthPlain, &mAnthPlain)
	if _, hasTools := mAnthPlain["tools"]; hasTools {
		t.Fatalf("Anthropic without tool history must omit tools, got %s", string(bodyAnthPlain))
	}

	// 4. Gemini: with tool history sets toolConfig.functionCallingConfig.mode=NONE; without tool history omits tools.
	// Also verify functionResponse + budgetWrapUpReminder are coalesced into a single user turn (never consecutive role:"user").
	aGem, _ := model.NewAdapter(model.Config{Dialect: model.DialectGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKey: "k", Model: "gemini-2.5-pro"})
	bmGem, _ := aGem.WithTools(tools)
	bodyGemHist, _, err := bmGem.(*model.Adapter).BuildRequestBodyWithOpts(toolHistMsgs, opts, true)
	if err != nil {
		t.Fatal(err)
	}
	var mGemHist map[string]any
	_ = json.Unmarshal(bodyGemHist, &mGemHist)
	tcfg, _ := mGemHist["toolConfig"].(map[string]any)
	fcc, _ := tcfg["functionCallingConfig"].(map[string]any)
	if fcc["mode"] != "NONE" {
		t.Fatalf("Gemini with tool history must set toolConfig.functionCallingConfig.mode=NONE, got %s", string(bodyGemHist))
	}
	if gemArr, ok := mGemHist["contents"].([]any); !ok || len(gemArr) != 3 {
		t.Fatalf("Gemini must coalesce [tool, user] into 3 alternating contents, got %s", string(bodyGemHist))
	}
}

func TestForcedWrapUpCoalescesTrailingSteeringUserMessage(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()

	cm := &wrapUpCaptureModel{
		responses: []*schema.Message{
			{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					{ID: "tc-1", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"runtime":"js","code":"6 * 7"}`}},
				},
			},
			schema.AssistantMessage("已按追加指令完成汇总：6×7=42。", nil),
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-wrapup-steering-coalesce",
		Model:           cm,
		EnableStreaming: true,
		MaxToolSteps:    1,
		EvalPolicy:      EvalPolicy{MobileMode: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Queue mid-turn steering during call 0 so drainSteeringIntoTurn appends a
	// schema.User message right after tool execution and immediately before
	// runForcedWrapUp triggers on MaxToolSteps=1.
	cm.onCall = func(callIdx int) {
		if callIdx == 0 {
			sess.Harness.Steering.Push("请同时用中文给出最终结论")
		}
	}

	res, err := sess.SendContent(ctx, "计算 6*7", nil, "")
	if err != nil {
		t.Fatalf("SendContent failed: %v", err)
	}
	if !strings.Contains(res.Text, "42") {
		t.Fatalf("unexpected reply: %q", res.Text)
	}
	if cm.calls != 2 {
		t.Fatalf("expected 2 model calls (1 tool step + 1 wrap-up), got %d", cm.calls)
	}
	wrapIn := cm.seenInputs[1]
	for i := 1; i < len(wrapIn); i++ {
		if wrapIn[i-1] != nil && wrapIn[i] != nil && wrapIn[i-1].Role == schema.User && wrapIn[i].Role == schema.User {
			t.Fatalf("runForcedWrapUp emitted consecutive schema.User messages at %d-%d: %+v", i-1, i, wrapIn)
		}
	}
	last := wrapIn[len(wrapIn)-1]
	if last == nil || last.Role != schema.User ||
		!strings.Contains(last.Content, "请同时用中文给出最终结论") ||
		!strings.Contains(last.Content, "Step budget reached. Tools are now disabled for this turn.") {
		t.Fatalf("expected steering + budgetWrapUpReminder coalesced into single trailing User message, got %+v", last)
	}
}

func TestResolveModelProfileBudgets_DefaultMaxSessionTokensUnlimitedAcrossMultiDaySessions(t *testing.T) {
	prof := &model.ModelProfile{
		Name:                  "gpt-4o",
		Dialect:               model.DialectOpenAI,
		ContextWindow:         128000,
		CompactThresholdRatio: 0.8,
	}
	// Default (Settings.MaxSessionTokens == 0): MUST stay 0 (unlimited cumulative billing).
	bcfg, _, _ := resolveModelProfileBudgets(HarnessConfig{ModelProfile: prof})
	if bcfg.MaxSessionTokens != 0 {
		t.Fatalf("expected default MaxSessionTokens == 0 (unlimited), got %d", bcfg.MaxSessionTokens)
	}

	// Explicit user override (> 0): MUST be respected.
	bcfgExplicit, _, _ := resolveModelProfileBudgets(HarnessConfig{ModelProfile: prof, MaxSessionTokens: 500000})
	if bcfgExplicit.MaxSessionTokens != 500000 {
		t.Fatalf("expected explicit MaxSessionTokens == 500000, got %d", bcfgExplicit.MaxSessionTokens)
	}

	// End-to-end multi-turn verification: accumulate > 1x ContextWindow cumulative billing
	// across turns with small active context and prove tools are NEVER locked out!
	ctx := context.Background()
	vault := t.TempDir()
	cm := &wrapUpCaptureModel{
		responses: []*schema.Message{
			// Turn 1: 80k billing tokens
			{
				Role:         schema.Assistant,
				Content:      "Turn 1 done",
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 78000, CompletionTokens: 2000}},
			},
			// Turn 2: 80k billing tokens -> cumulative 160k > 128k ContextWindow!
			{
				Role:         schema.Assistant,
				Content:      "Turn 2 done",
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 78000, CompletionTokens: 2000}},
			},
			// Turn 3: tool call MUST still execute cleanly (not locked out by budget_reached!)
			{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					{ID: "tc-day7", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"runtime":"js","code":"100 + 23"}`}},
				},
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 20000, CompletionTokens: 200}},
			},
			{
				Role:         schema.Assistant,
				Content:      "Turn 3 tool result: 123",
				ResponseMeta: &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: 20500, CompletionTokens: 100}},
			},
		},
	}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-multiday-unlimited",
		Model:           cm,
		ModelProfile:    prof,
		EnableStreaming: true,
		EvalPolicy:      EvalPolicy{MobileMode: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.SendContent(ctx, "Turn 1", nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.SendContent(ctx, "Turn 2", nil, ""); err != nil {
		t.Fatal(err)
	}
	res3, err := sess.SendContent(ctx, "Turn 3 compute 100+23", nil, "")
	if err != nil {
		t.Fatalf("Turn 3 failed: %v", err)
	}
	if !strings.Contains(res3.Text, "123") {
		t.Fatalf("expected Turn 3 tool call to succeed after 160k cumulative billing, got %q", res3.Text)
	}
	// Verify tool actually executed (not skipped with budget_reached)
	foundTool123 := false
	for _, msg := range cm.seenInputs[3] {
		if msg != nil && msg.Role == schema.Tool && strings.Contains(msg.Content, "123") {
			foundTool123 = true
		}
	}
	if !foundTool123 {
		t.Fatalf("expected Turn 3 tool execution output '123', got inputs=%+v", cm.seenInputs[3])
	}
}

type omitDecisionSummarizer struct {
	seenSystem string
	seenUser   string
}

func (s *omitDecisionSummarizer) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return s, nil
}

func (s *omitDecisionSummarizer) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := s.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](2)
	go func() {
		defer sw.Close()
		sw.Send(msg, nil)
	}()
	return sr, nil
}

func (s *omitDecisionSummarizer) Generate(_ context.Context, input []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	if len(input) > 0 && input[0] != nil {
		s.seenSystem = input[0].Content
	}
	if len(input) > 1 && input[1] != nil {
		s.seenUser = input[1].Content
	}
	// Intentionally OMIT the user's ask_user decision to prove EnsureConfirmedDecisions backfills it!
	return schema.AssistantMessage("## Active Work\nProceeding with western blot blocking prep.\n## Confirmed Decisions (User)\n- (omitted by careless summarizer)\n## Constraints\nKeep 4C storage.\n## Context\nNo extra refs.", nil), nil
}

func TestAskUserConfirmedDecision_SurvivesCompactionEvenWhenSummarizerOmitsIt(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()

	// Scripted turn 1 calls ask_user -> confirmed via sync AskUserHandler -> answers "5% BSA (w/v), 4°C 过夜".
	turnModel := &wrapUpCaptureModel{
		responses: []*schema.Message{
			{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{
					{ID: "ask-1", Type: "function", Function: schema.FunctionCall{
						Name:      "ask_user",
						Arguments: `{"question":"封闭液与孵育条件偏好？","options":["5% BSA (w/v), 4°C 过夜","5% 脱脂奶粉, 室温 1h"]}`,
					}},
				},
			},
			schema.AssistantMessage("好的，已确认采用 5% BSA (w/v), 4°C 过夜封闭。", nil),
		},
	}
	summ := &omitDecisionSummarizer{}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-dec-anchor",
		Model:           turnModel,
		SummarizerModel: summ,
		EnableStreaming: true,
		AskUserHandler: func(_ context.Context, req AskUserRequest) (string, error) {
			return "5% BSA (w/v), 4°C 过夜", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.SendContent(ctx, "帮我设计 Western blot 封闭方案", nil, ""); err != nil {
		t.Fatalf("SendContent failed: %v", err)
	}

	// Verify confirmed_decision journal entry exists in SessionTree AND WorkspaceLedger.
	lin, err := sess.Harness.Tree.Lineage(sess.Harness.Tree.ActiveLeaf())
	if err != nil {
		t.Fatal(err)
	}
	foundJournal := false
	for _, e := range lin {
		if e.Kind == "confirmed_decision" && e.Question == "封闭液与孵育条件偏好？" && e.Answer == "5% BSA (w/v), 4°C 过夜" {
			foundJournal = true
		}
	}
	if !foundJournal {
		t.Fatalf("expected persisted confirmed_decision entry in SessionTree, got %+v", lin)
	}

	// Add extra messages so compaction summarizes earlier turns.
	for i := 0; i < 4; i++ {
		_, _ = sess.Harness.Tree.Append(tx.SessionEntry{Kind: "user", Role: "user", Content: "补充问题"})
		_, _ = sess.Harness.Tree.Append(tx.SessionEntry{Kind: "assistant", Role: "assistant", Content: "补充回复"})
	}

	cres, err := sess.CompactNowWithFocus(ctx, "")
	if err != nil {
		t.Fatalf("CompactNowWithFocus failed: %v", err)
	}
	if cres == nil || cres.SummarizedCount == 0 {
		t.Fatalf("expected compaction to summarize turns, got %+v", cres)
	}

	// Verify <confirmed-decisions> was injected into compaction prompt ahead of transcript.
	if !strings.Contains(summ.seenUser, "<confirmed-decisions>") || !strings.Contains(summ.seenUser, "5% BSA (w/v), 4°C 过夜") {
		t.Fatalf("expected <confirmed-decisions> injected ahead of transcript, got:\n%s", summ.seenUser)
	}

	// Verify EnsureConfirmedDecisions backfilled the omitted decision verbatim even though summarizer dropped it!
	afterLin, err := sess.Harness.Tree.Lineage(sess.Harness.Tree.ActiveLeaf())
	if err != nil {
		t.Fatal(err)
	}
	rebuilt := reconstructMessages(afterLin)
	if len(rebuilt) == 0 || rebuilt[0].Role != schema.System {
		t.Fatalf("expected compacted system message first, got %+v", rebuilt)
	}
	compMsg := rebuilt[0].Content
	if !strings.Contains(compMsg, "## Confirmed Decisions (User)") ||
		!strings.Contains(compMsg, "封闭液与孵育条件偏好？ -> 5% BSA (w/v), 4°C 过夜") {
		t.Fatalf("expected EnsureConfirmedDecisions to preserve verbatim decision across compaction, got:\n%s", compMsg)
	}

	// Verify idempotency of EnsureConfirmedDecisions.
	once := compaction.EnsureConfirmedDecisions(compMsg, []compaction.ConfirmedDecision{{Question: "封闭液与孵育条件偏好？", Answer: "5% BSA (w/v), 4°C 过夜"}})
	if once != compMsg {
		t.Fatalf("EnsureConfirmedDecisions must be idempotent:\nbefore:\n%s\nafter:\n%s", compMsg, once)
	}
}

type cancelBeforeTTFTModel struct {
	calls      int
	seenInputs [][]*schema.Message
}

func (m *cancelBeforeTTFTModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *cancelBeforeTTFTModel) Generate(ctx context.Context, input []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	m.calls++
	m.seenInputs = append(m.seenInputs, cloneMessages(input))
	if m.calls == 1 {
		// Simulate user pressing Stop before first token arrives.
		return nil, context.Canceled
	}
	return schema.AssistantMessage("已按新指令完成分析。", nil), nil
}

func (m *cancelBeforeTTFTModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](2)
	go func() {
		defer sw.Close()
		sw.Send(msg, nil)
	}()
	return sr, nil
}

func TestPreTTFTCancelTombstoneAndWireReplayHygiene(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	cm := &cancelBeforeTTFTModel{}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       vault,
		SessionID:       "s-pre-ttft-cancel",
		Model:           cm,
		EnableStreaming: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Turn 1: cancelled before first byte (0-byte pre-TTFT abort).
	_, err = sess.SendContent(ctx, "旧请求：帮我查 500 篇文献", nil, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Verify 0-byte Cancelled tombstone WAS persisted in JSONL!
	entries, err := LoadHistoryMessages(vault, "s-pre-ttft-cancel")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected user + cancelled tombstone persisted, got %d entries: %+v", len(entries), entries)
	}
	last := entries[len(entries)-1]
	if last.Kind != "assistant" || !last.Cancelled || last.Content != "" {
		t.Fatalf("expected 0-byte Cancelled assistant tombstone, got %+v", last)
	}

	// Turn 2: subsequent Send must coalesce the interrupted user turn and NEVER emit
	// hollow assistant messages or adjacent user turns on the wire!
	res2, err := sess.SendContent(ctx, "新请求：直接算 5% BSA 配液", nil, "")
	if err != nil {
		t.Fatalf("Turn 2 failed: %v", err)
	}
	if !strings.Contains(res2.Text, "已按新指令完成分析") {
		t.Fatalf("unexpected Turn 2 reply: %q", res2.Text)
	}

	wire2 := cm.seenInputs[1]
	userCount := 0
	for i, msg := range wire2 {
		if msg == nil {
			continue
		}
		if msg.Role == schema.Assistant && strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0 {
			t.Fatalf("hollow assistant message leaked onto wire at index %d", i)
		}
		if i > 0 && wire2[i-1] != nil && wire2[i-1].Role == schema.User && msg.Role == schema.User {
			t.Fatalf("adjacent user messages leaked onto wire at index %d-%d", i-1, i)
		}
		if msg.Role == schema.User {
			userCount++
			if !strings.Contains(msg.Content, cancelledTurnCoalesceNotice) || !strings.Contains(msg.Content, "新请求：直接算 5% BSA 配液") {
				t.Fatalf("expected coalesced user message with cancel notice, got: %q", msg.Content)
			}
		}
	}
	if userCount != 1 {
		t.Fatalf("expected exactly 1 coalesced user message on wire, got %d", userCount)
	}

	// Also test reconstructMessages orphaned tool_use -> synthetic aborted tool_result + arg JSON repair.
	dirtyEntries := []tx.SessionEntry{
		{ID: "u1", Kind: "user", Role: "user", Content: "Step 1"},
		{ID: "a1", Kind: "assistant", Role: "assistant", Content: "", ToolCalls: []tx.ToolCallRecord{
			{ID: "call-orphan", Type: "function", Name: "eval", Arguments: ""},
		}},
		{ID: "u2", Kind: "user", Role: "user", Content: "Step 2"},
	}
	rebuilt := reconstructMessages(dirtyEntries)
	if len(rebuilt) != 4 {
		t.Fatalf("expected [user, assistant(tool_call), synthetic aborted tool_result, user], got %d: %+v", len(rebuilt), rebuilt)
	}
	if rebuilt[1].ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("expected empty tool args sanitized to {}, got %q", rebuilt[1].ToolCalls[0].Function.Arguments)
	}
	if rebuilt[2].Role != schema.Tool || rebuilt[2].ToolCallID != "call-orphan" || !strings.Contains(rebuilt[2].Content, "Aborted") {
		t.Fatalf("expected synthetic aborted tool result for orphan tool_call, got %+v", rebuilt[2])
	}
}

func TestHelpCardsMassVolumeAndUTF8SafeTruncation(t *testing.T) {
	ctx := context.Background()
	rt := &ReadTool{Router: source.NewRouter(source.RouterConfig{VaultRoot: t.TempDir()})}
	for _, uri := range []string{"help://cards/mass_volume", "help://cards/wv_prep", "help://cards/solid_prep"} {
		out, err := rt.InvokableRun(ctx, `{"uri":"`+uri+`"}`)
		if err != nil {
			t.Fatalf("read(%s) failed: %v", uri, err)
		}
		if !strings.Contains(out, "mass_volume") || !strings.Contains(out, "mass_needed") {
			t.Fatalf("unexpected %s response: %s", uri, out)
		}
	}

	prefix := BuildStaticPrefixWithACI("")
	if !strings.Contains(prefix, ".csv/.tsv") || !strings.Contains(prefix, "MODE_LAB_WRITE_SHIELD") {
		t.Fatalf("expected static prefix to include .csv/.tsv guidance and Iron Law #1 token guard:\n%s", prefix)
	}

	// Verify UTF-8 safe byte truncation across every possible Chinese byte boundary.
	cn := strings.Repeat("免疫荧光封闭液配制方案：", 30)
	for limit := 1; limit < 80; limit++ {
		got := truncateUTF8Bytes(cn, limit)
		if !utf8.ValidString(got) {
			t.Fatalf("truncateUTF8Bytes(limit=%d) produced invalid UTF-8: %q", limit, got)
		}
		if len(got) > limit {
			t.Fatalf("truncateUTF8Bytes(limit=%d) exceeded byte limit: len=%d", limit, len(got))
		}
	}
}

type usageOmittedStreamModel struct {
	chunks []string
}

func (m *usageOmittedStreamModel) Generate(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return schema.AssistantMessage(strings.Join(m.chunks, ""), nil), nil
}

func (m *usageOmittedStreamModel) Stream(_ context.Context, _ []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	sr, sw := schema.Pipe[*schema.Message](len(m.chunks) + 1)
	go func() {
		defer sw.Close()
		for _, ch := range m.chunks {
			sw.Send(schema.AssistantMessage(ch, nil), nil)
		}
	}()
	return sr, nil
}

func (m *usageOmittedStreamModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func TestRuntime_StreamOmittedUsageFallbackContextTokens(t *testing.T) {
	ctx := context.Background()
	mdl := &usageOmittedStreamModel{
		chunks: []string{"结合流式细胞术杀伤实验数据，", "在 10:1 效靶比下 CAR-T 组的特异裂解率达到 84.3%。"},
	}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:       t.TempDir(),
		SessionID:       "s-omitted-usage-fallback",
		Model:           mdl,
		EnableStreaming: true,
		EvalPolicy:      EvalPolicy{MobileMode: true},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	res, err := sess.SendContent(ctx, "请分析 CAR-T 24h 杀伤数据并计算不同效靶比下的裂解率均值。", nil, "")
	if err != nil {
		t.Fatalf("SendContent: %v", err)
	}
	if res.ActiveContextTokens <= 0 {
		t.Fatalf("expected non-zero ActiveContextTokens fallback when provider omits usage, got %d", res.ActiveContextTokens)
	}
	// Billing counters must remain honest (0) when no API usage was reported.
	if res.InputTokens != 0 || res.OutputTokens != 0 || res.CostUSD != 0 {
		t.Fatalf("expected API billing counters to remain 0 when provider omits usage, got in=%d out=%d cost=%v", res.InputTokens, res.OutputTokens, res.CostUSD)
	}
	sess.Harness.Bus.Close()
	sawCtxEvent := false
	for ev := range evCh {
		if ev.Kind == control.EventContextUsage && ev.ContextTokens > 0 {
			sawCtxEvent = true
		}
	}
	if !sawCtxEvent {
		t.Fatal("expected EventContextUsage with ContextTokens > 0 emitted on bus when stream omits usage")
	}
}
