package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	modelpkg "github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

var loopCallSeq atomic.Int64

// LoopTool is the unified, Eino-ADK-free tool contract executed by runLoop.
// Read-only tools execute concurrently in a batch; mutating tools execute
// serially through the single middleware pipeline (repair -> budget ->
// approval gate -> execute -> post-write SciGraph diagnostics -> telemetry).
type LoopTool struct {
	Name       string
	Info       *schema.ToolInfo
	ReadOnly   bool
	MutatesDoc bool

	// Run executes a non-approval tool (or read-only / draft-first compute tool).
	Run func(ctx context.Context, callID, argsJSON string) (string, error)

	// PrepareWrite validates and builds a pure-JSON PendingWrite without mutating disk.
	// If BlockedOutput != "", the middleware returns BlockedOutput immediately (e.g. ModeLab).
	// If SkipApproval == true, the middleware commits immediately via CommitWrite.
	PrepareWrite func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error)
	CommitWrite  func(ctx context.Context, pw *PendingWrite) (string, error)
	DeclineWrite func(ctx context.Context, pw *PendingWrite) (string, error)
}

// PendingWrite is the gob-free pure-JSON state for any suspended mutating tool call.
type PendingWrite struct {
	ToolName       string                      `json:"tool_name"`
	CallID         string                      `json:"call_id"`
	ArgsJSON       string                      `json:"args_json"`
	URI            string                      `json:"uri"`
	ExpectedHash   string                      `json:"expected_hash"`
	IdempotencyKey string                      `json:"idempotency_key"`
	DiffPreview    string                      `json:"diff_preview"`
	OpsJSON        json.RawMessage             `json:"ops_json,omitempty"`
	PreparedAction *host.WorkspaceEditPrepared `json:"prepared_action,omitempty"`
	ForceApproval  bool                        `json:"force_approval,omitempty"`
	UserAnswer     string                      `json:"user_answer,omitempty"`
	IsComputeDraft bool                        `json:"is_compute_draft,omitempty"`
	IsACI          bool                        `json:"is_aci,omitempty"`
	SkipApproval   bool                        `json:"-"`
	BlockedOutput  string                      `json:"-"`
}

// QueuedToolCall persists a single tool call inside a LoopCheckpoint.
type QueuedToolCall struct {
	ID        string `json:"id"`
	Type      string `json:"type,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// SavedMessage is a clean, gob-free JSON representation of schema.Message for checkpoints.
type SavedMessage struct {
	Role      string           `json:"role"`
	Content   string           `json:"content,omitempty"`
	Reasoning string           `json:"reasoning,omitempty"`
	ToolCalls []QueuedToolCall `json:"tool_calls,omitempty"`
	ToolID    string           `json:"tool_call_id,omitempty"`
	ToolName  string           `json:"tool_name,omitempty"`
}

// LoopCheckpoint persists a suspended turn on disk as plain JSON (zero gob).
type LoopCheckpoint struct {
	CheckpointID   string           `json:"checkpoint_id"`
	InterruptID    string           `json:"interrupt_id"`
	TurnID         string           `json:"turn_id"`
	SessionID      string           `json:"session_id"`
	Pending        PendingWrite     `json:"pending"`
	RemainingCalls []QueuedToolCall `json:"remaining_calls,omitempty"`
	Messages       []SavedMessage   `json:"messages"`
}

// LoopConfig configures a single execution of runLoop (shared by main sessions
// and delegated read-only subagents).
type LoopConfig struct {
	SessionID        string
	TurnID           string
	ParentTurnID     string // non-empty for delegated subagents
	AgentID          string // non-empty for delegated subagents (agent://<id>)
	Model            einomodel.ToolCallingChatModel
	ModelProfile     *modelpkg.ModelProfile
	Instruction      string
	Tools            []LoopTool
	EnableStreaming  bool
	MaxIterations    int
	VaultRoot        string
	ApprovalMode     ApprovalMode
	AlwaysAskEdit    bool
	AutoApproveEdit  bool
	HasSessionGrant  func(key string) bool
	Bus              *control.EventBus
	Steering         *control.SteeringQueue
	Doom             *control.DoomLoopGuard
	Repeat           *control.RepeatCallGuard
	ValGuard         *control.ValidationErrorGuard
	Watchdog         *control.WatchdogConfig
	Budget           *control.BudgetGuard
	Trace            *tx.TraceLogger
	Tree             *tx.SessionTree
	DiagnosePostEdit func() []aci.DiagnosticItem
	DocHashFn        func() string
	// MidTurnCompact optionally checks and trims/compacts msgs between loop steps.
	// When it returns a non-nil CompactionResult with SummarizedCount > 0, the
	// loop records it on LoopOutcome.MidTurnCompactions so the caller persists it
	// across ALL exit paths (normal, cancel, watchdog, error, approval pause).
	MidTurnCompact func(ctx context.Context, msgs []*schema.Message, lastPromptTokens int) ([]*schema.Message, *compaction.CompactionResult, error)
	// ForceCompact strips/compacts history once on HTTP 400/413 context-overflow
	// or above-threshold FinishReason=="length" truncation before retrying cleanly.
	ForceCompact func(ctx context.Context, msgs []*schema.Message, reason string) ([]*schema.Message, *compaction.CompactionResult, error)
	// AboveCompactThreshold reports whether current msgs/usage are at or above
	// the compaction threshold (used to route FinishReason=="length").
	AboveCompactThreshold func(msgs []*schema.Message, lastPromptTokens int) bool
	// PrefixGuard monitors append-only prefix immutability and warm->cold cache
	// invalidation across LLM steps, emitting EventCacheInvalidated on anomalies.
	PrefixGuard *PrefixEpochGuard
}

// LoopOutcome describes the final or suspended state of a runLoop invocation.
type LoopOutcome struct {
	Text                 string
	Reasoning            string
	LastEntryID          string // SessionTree entry ID of the persisted assistant entry
	InputTokens          int    // cumulative billing prompt tokens across steps
	CachedTokens         int    // cumulative billing cached tokens across steps
	CacheWriteTokens     int    // cumulative billing cache write tokens across steps
	OutputTokens         int    // cumulative billing output tokens across steps
	ActiveContextTokens  int    // active context occupancy (PromptTokens + OutputTokens of latest non-aborted API step)
	LastStepPromptTokens int    // PromptTokens of latest non-aborted API step
	FinishReason         string
	CostUSD              float64
	Provider             string
	ResolvedModel        string
	FirstTokenMs         int64
	TotalLatencyMs       int64
	Checkpoint           *LoopCheckpoint                // non-nil when paused awaiting user approval
	MidTurnCompactions   []*compaction.CompactionResult // compactions occurred mid-turn for guaranteed persistence
}

const (
	budgetWrapUpReminder      = "<system-reminder>Step budget reached. Tools are now disabled for this turn. Deliver your best final scientific answer and any computed cards/tables right now from completed work; clearly mark any unfinished items instead of attempting further tool calls.</system-reminder>"
	invalidArgsWrapUpReminder = "<system-reminder>Repeated [INVALID_ARGS] schema errors triggered the circuit breaker. Tools are now disabled for this turn. Stop retrying malformed tool calls, summarize what succeeded and what still needs adjustment, and deliver your concise final response now.</system-reminder>"
)

func isInvalidArgsErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "[INVALID_ARGS]")
}

func isInvalidArgsContent(content string) bool {
	return strings.Contains(content, "[INVALID_ARGS]") || strings.Contains(content, "repeated_validation_error")
}

func verbatimToolExample(toolName string) string {
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "edit":
		return `{"uri":"asterml://current","edits":[{"old_text":"exact line","new_text":"replacement line"}]}`
	case "act":
		return `{"action":"pantry.upsert","target":"pantry://items","params":{"name":"PBS","vendor":"Thermo"}}`
	case "read":
		return `{"uri":"asterml://current/raw"}`
	case "eval":
		return `{"runtime":"python","code":"print(1 + 1)"}`
	case "ask_user":
		return `{"question":"Choose option","options":["Option A","Option B"]}`
	case "delegate":
		return `{"task":"Summarize protocol steps"}`
	default:
		return ""
	}
}

func isBudgetExhausted(cfg LoopConfig) bool {
	if cfg.Budget == nil {
		return false
	}
	stats := cfg.Budget.Stats()
	bcfg := cfg.Budget.Config()
	if bcfg.MaxToolSteps > 0 && stats.ToolSteps >= bcfg.MaxToolSteps {
		return true
	}
	if bcfg.MaxSessionTokens > 0 && stats.SessionTokens >= bcfg.MaxSessionTokens {
		return true
	}
	return false
}

// runLoop executes the pure-Go deterministic agent loop modeled on pi-mono's
// agent-loop.ts spine:
//
//	turn_start -> stream LLM (with empty-reply, runaway & reasoning-loop guards) ->
//	parallel read-only tools + serial mutating tools via ONE middleware ->
//	mid-turn SteeringQueue.Drain() -> repeat until stop / approval / budget wrap-up / abort.
func runLoop(ctx context.Context, cfg LoopConfig, initialMsgs []*schema.Message, resume *LoopCheckpoint, approved *bool, turnStart time.Time) (*LoopOutcome, error) {
	out := &LoopOutcome{}
	if cfg.Repeat == nil {
		cfg.Repeat = control.NewRepeatCallGuard(3)
	}
	if cfg.ValGuard == nil {
		cfg.ValGuard = control.NewValidationErrorGuard(3)
	}
	var wd *control.StreamWatchdog
	if cfg.Watchdog != nil {
		var cleanup context.CancelFunc
		ctx, wd, cleanup = control.WatchContext(ctx, *cfg.Watchdog)
		defer cleanup()
	}

	toolByName := make(map[string]LoopTool, len(cfg.Tools))
	toolInfos := make([]*schema.ToolInfo, 0, len(cfg.Tools))
	for _, tl := range cfg.Tools {
		toolByName[tl.Name] = tl
		if tl.Info != nil {
			toolInfos = append(toolInfos, tl.Info)
		}
	}

	boundModel := cfg.Model
	if boundModel != nil && len(toolInfos) > 0 {
		bm, err := cfg.Model.WithTools(toolInfos)
		if err != nil {
			return out, err
		}
		boundModel = bm
	}

	msgs := cloneMessages(initialMsgs)
	if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System || msgs[0].Content != cfg.Instruction) {
		msgs = append([]*schema.Message{schema.SystemMessage(cfg.Instruction)}, msgs...)
	}

	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 24
	}
	emptyRetried := false
	streamGuardRetried := false
	overflowCompacted := false
	lengthCompacted := false
	lastStepHadToolError := false
	lastStepPromptTokens := 0
	invalidArgsTool := ""
	invalidArgsStreak := 0

	runForcedWrapUpWithReminder := func(reminder string) (*LoopOutcome, error) {
		if strings.TrimSpace(reminder) == "" {
			reminder = budgetWrapUpReminder
		}
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.Canceled) && out.LastEntryID == "" {
				out.LastEntryID = persistCancelledAssistantEntry(cfg, "", "", out, turnStart)
			}
			return out, err
		}
		wrapMsgs := cloneMessages(msgs)
		wrapMsgs = appendOrCoalesceUserMessage(wrapMsgs, schema.UserMessage(reminder), false)
		prevOutText := out.Text
		prevOutReasoning := out.Reasoning
		wd.ResetForNextStream()
		assistantMsg, _, err := invokeModelWithOpts(ctx, boundModel, wrapMsgs, cfg, out, turnStart, wd, einomodel.WithToolChoice(schema.ToolChoiceForbidden))
		if err != nil && isToolChoiceRejectionError(err) {
			out.Text = prevOutText
			out.Reasoning = prevOutReasoning
			wd.ResetForNextStream()
			assistantMsg, _, err = invokeModelWithOpts(ctx, boundModel, wrapMsgs, cfg, out, turnStart, wd)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				partialText := strings.TrimPrefix(out.Text, prevOutText)
				if prevOutText != "" {
					partialText = strings.TrimLeft(partialText, "\n")
				}
				partialReasoning := strings.TrimPrefix(out.Reasoning, prevOutReasoning)
				out.LastEntryID = persistCancelledAssistantEntry(cfg, partialText, partialReasoning, out, turnStart)
			}
			if wd != nil {
				if tripped, reason := wd.Tripped(); tripped {
					return out, fmt.Errorf("%w: %s", control.ErrWatchdogTimeout, reason)
				}
			}
			return out, err
		}
		if assistantMsg == nil {
			assistantMsg = schema.AssistantMessage("", nil)
		}
		// Never execute further tools after wrap-up even if a relay ignored tool_choice.
		assistantMsg.ToolCalls = nil
		if assistantMsg.ResponseMeta != nil && assistantMsg.ResponseMeta.FinishReason != "" {
			out.FinishReason = assistantMsg.ResponseMeta.FinishReason
		}
		out.LastEntryID = persistAssistantEntry(cfg, assistantMsg, buildTurnUsageRecord(cfg, out, turnStart), false)
		return out, nil
	}
	runForcedWrapUp := func() (*LoopOutcome, error) {
		return runForcedWrapUpWithReminder(budgetWrapUpReminder)
	}

	// If resuming from a suspended approval checkpoint, finish the pending write
	// and any remaining tool calls from that batch before the next LLM call.
	if resume != nil {
		msgs = restoreMessages(resume.Messages)
		if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System || msgs[0].Content != cfg.Instruction) {
			msgs = append([]*schema.Message{schema.SystemMessage(cfg.Instruction)}, msgs...)
		}
		tl, ok := toolByName[resume.Pending.ToolName]
		if !ok {
			return out, fmt.Errorf("unknown tool %q in approval checkpoint", resume.Pending.ToolName)
		}
		approve := approved != nil && *approved
		var resText string
		var resErr error
		start := time.Now()
		if approve {
			if tl.CommitWrite != nil {
				resText, resErr = tl.CommitWrite(ctx, &resume.Pending)
			} else {
				resErr = fmt.Errorf("tool %q has no CommitWrite handler", tl.Name)
			}
			if resErr == nil && tl.MutatesDoc {
				resText = attachPostEditDiagnostics(resText, cfg.DiagnosePostEdit)
			}
		} else {
			if tl.DeclineWrite != nil {
				resText, resErr = tl.DeclineWrite(ctx, &resume.Pending)
			} else {
				resText = `{"ok":false,"status":"blocked","error":{"code":"DECLINED_BY_USER","message":"document write declined by user"}}`
			}
		}
		diffPreview := ""
		if approve && resErr == nil && (tl.MutatesDoc || strings.EqualFold(tl.Name, "edit")) {
			diffPreview = resume.Pending.DiffPreview
		}
		finalText, middlewareErr := recordToolOutcome(cfg, tl.Name, resume.Pending.CallID, resume.Pending.ArgsJSON, start, resText, approve && resErr == nil && tl.MutatesDoc, resErr, diffPreview)
		if middlewareErr != nil {
			if !strings.HasPrefix(finalText, "[TOOL_ERROR]") {
				finalText = fmt.Sprintf("[TOOL_ERROR] %s", middlewareErr.Error())
			}
			lastStepHadToolError = true
		}
		msgs = appendToolResult(cfg, msgs, resume.Pending.CallID, tl.Name, finalText, diffPreview)

		if len(resume.RemainingCalls) > 0 {
			rem := fromQueuedCalls(resume.RemainingCalls)
			batchResults, paused, hadErr := executeToolBatch(ctx, cfg, toolByName, rem, msgs)
			for _, br := range batchResults {
				msgs = appendToolResult(cfg, msgs, br.callID, br.toolName, br.content, br.diffPreview)
			}
			if hadErr {
				lastStepHadToolError = true
			}
			if paused != nil {
				paused.CheckpointID = resume.CheckpointID
				out.Checkpoint = paused
				return out, nil
			}
		}
		drainSteeringIntoTurn(cfg, &msgs)
		if isBudgetExhausted(cfg) {
			return runForcedWrapUp()
		}
	}

	applyForcedCompaction := func(reason string) bool {
		if cfg.ForceCompact == nil {
			return false
		}
		nextMsgs, cres, cerr := cfg.ForceCompact(ctx, msgs, reason)
		if cerr != nil || len(nextMsgs) == 0 {
			return false
		}
		msgs = nextMsgs
		if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System || msgs[0].Content != cfg.Instruction) {
			msgs = append([]*schema.Message{schema.SystemMessage(cfg.Instruction)}, msgs...)
		}
		if cfg.PrefixGuard != nil {
			cfg.PrefixGuard.AdvanceEpoch(reason)
		}
		if cres != nil && cres.SummarizedCount > 0 {
			out.MidTurnCompactions = append(out.MidTurnCompactions, cres)
			if rem := compaction.PostCompactionReminder(cres); rem != "" {
				msgs = PruneStaleSystemReminders(msgs, false)
				msgs = append(msgs, schema.UserMessage(rem))
			}
		}
		return true
	}

	for iter := 0; iter < maxIter; iter++ {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.Canceled) && out.LastEntryID == "" {
				out.LastEntryID = persistCancelledAssistantEntry(cfg, "", "", out, turnStart)
			}
			return out, err
		}
		if iter > 0 && isBudgetExhausted(cfg) {
			return runForcedWrapUp()
		}
		if iter > 0 && cfg.MidTurnCompact != nil {
			promptForCheck := lastStepPromptTokens
			if promptForCheck <= 0 {
				promptForCheck = out.InputTokens
			}
			if nextMsgs, cres, cerr := cfg.MidTurnCompact(ctx, msgs, promptForCheck); cerr == nil && len(nextMsgs) > 0 {
				msgs = nextMsgs
				if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System || msgs[0].Content != cfg.Instruction) {
					msgs = append([]*schema.Message{schema.SystemMessage(cfg.Instruction)}, msgs...)
				}
				if cres != nil && cres.SummarizedCount > 0 {
					if cfg.PrefixGuard != nil {
						cfg.PrefixGuard.AdvanceEpoch("mid_turn_compaction")
					}
					out.MidTurnCompactions = append(out.MidTurnCompactions, cres)
					if rem := compaction.PostCompactionReminder(cres); rem != "" {
						msgs = PruneStaleSystemReminders(msgs, false)
						msgs = append(msgs, schema.UserMessage(rem))
					}
				}
			}
		}
		if cfg.ModelProfile != nil && cfg.ModelProfile.InjectStepReminder && lastStepHadToolError {
			msgs = append(msgs, schema.UserMessage("[Step Reminder] A previous tool call returned an error. Inspect the exact error/diagnostics and correct the parameters before retrying."))
		}
		lastStepHadToolError = false

		if cfg.PrefixGuard != nil {
			if rep, drift := cfg.PrefixGuard.CheckPrefix(cfg.Instruction, msgs); drift {
				publishLoopEvent(cfg, control.HarnessEvent{
					Kind:  EventCacheInvalidated,
					Text:  rep.FormatSummary(),
					Error: rep.Reason,
				})
			}
		}

		prevOutText := out.Text
		prevOutReasoning := out.Reasoning
		wd.ResetForNextStream()
		assistantMsg, stepSample, err := invokeModelWithOpts(ctx, boundModel, msgs, cfg, out, turnStart, wd)
		if err != nil {
			if !overflowCompacted && modelpkg.IsContextOverflowError(err) && cfg.ForceCompact != nil {
				overflowCompacted = true
				out.Text = prevOutText
				out.Reasoning = prevOutReasoning
				if applyForcedCompaction("context_overflow") {
					continue
				}
			}
			if !streamGuardRetried && (err == control.ErrRunawayToolArgs || err == control.ErrReasoningLoop) {
				streamGuardRetried = true
				publishLoopEvent(cfg, control.HarnessEvent{
					Kind:  control.EventDoomLoopTriggered,
					Error: err.Error(),
				})
				msgs = append(msgs, schema.UserMessage("[System] Your previous generation entered a repetitive loop ("+err.Error()+") and was stopped. Emit a concise, non-repetitive response or corrected tool call now."))
				continue
			}
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				partialText := strings.TrimPrefix(out.Text, prevOutText)
				if prevOutText != "" {
					partialText = strings.TrimLeft(partialText, "\n")
				}
				partialReasoning := strings.TrimPrefix(out.Reasoning, prevOutReasoning)
				// Always persist a Cancelled tombstone even on 0-byte pre-TTFT abort
				// so UI reload renders "已停止生成" cleanly instead of an orphaned user bubble.
				out.LastEntryID = persistCancelledAssistantEntry(cfg, partialText, partialReasoning, out, turnStart)
			}
			if wd != nil {
				if tripped, reason := wd.Tripped(); tripped {
					return out, fmt.Errorf("%w: %s", control.ErrWatchdogTimeout, reason)
				}
			}
			return out, err
		}
		if stepSample.PromptTokens > 0 {
			lastStepPromptTokens = stepSample.PromptTokens
		}
		if cfg.PrefixGuard != nil {
			if rep, busted := cfg.PrefixGuard.ObserveUsage(stepSample); busted {
				publishLoopEvent(cfg, control.HarnessEvent{
					Kind:  EventCacheInvalidated,
					Text:  rep.FormatSummary(),
					Error: rep.Reason,
				})
			}
		}
		if assistantMsg == nil {
			assistantMsg = schema.AssistantMessage("", nil)
		}

		finishReason := ""
		if assistantMsg.ResponseMeta != nil {
			finishReason = assistantMsg.ResponseMeta.FinishReason
		}
		out.FinishReason = finishReason

		// Inspect FinishReason ("length" / "max_tokens" / "incomplete"):
		// - Above compaction threshold: strip the truncated turn, run forced
		//   compaction once, and retry cleanly.
		// - Below threshold: keep partial output/valid tool calls and surface a
		//   clear output-limit note.
		if isLengthFinishReason(finishReason) {
			aboveThreshold := isAboveCompactThreshold(cfg, msgs, lastStepPromptTokens)
			if aboveThreshold && !lengthCompacted && cfg.ForceCompact != nil {
				lengthCompacted = true
				out.Text = prevOutText
				out.Reasoning = prevOutReasoning
				if applyForcedCompaction("length_above_threshold") {
					continue
				}
			}
			validCalls := filterValidToolCalls(assistantMsg.ToolCalls)
			assistantMsg.ToolCalls = validCalls
			if len(validCalls) == 0 {
				note := fmt.Sprintf("[Output truncated: reached model output token limit (finish_reason=%s). Send \"continue\" to resume.]", finishReason)
				needSep := strings.TrimSpace(out.Text) != ""
				appendSubTurnText(out, cfg, note, &needSep)
				if strings.TrimSpace(assistantMsg.Content) != "" {
					assistantMsg.Content += "\n\n" + note
				} else {
					assistantMsg.Content = note
				}
				out.LastEntryID = persistAssistantEntry(cfg, assistantMsg, buildTurnUsageRecord(cfg, out, turnStart), false)
				return out, nil
			}
		}

		// Empty-reply retry guard: reasoning-only output with empty visible content
		// and zero tool calls retries cleanly once instead of ending empty.
		if modelpkg.IsEmptyReasoningOnlyReply(assistantMsg) && !emptyRetried {
			emptyRetried = true
			msgs = append(msgs, assistantMsg)
			msgs = append(msgs, schema.UserMessage("[System] Your previous reply contained reasoning only with no visible answer or tool call. Please emit your concise final answer or call the needed tool now."))
			continue
		}

		if len(assistantMsg.ToolCalls) == 0 {
			out.LastEntryID = persistAssistantEntry(cfg, assistantMsg, buildTurnUsageRecord(cfg, out, turnStart), false)
			return out, nil
		}

		// Normalize any empty tool call IDs before persisting so assistant.ToolCalls
		// and subsequent tool results always share identical non-empty call_ids.
		for i := range assistantMsg.ToolCalls {
			if strings.TrimSpace(assistantMsg.ToolCalls[i].ID) == "" {
				assistantMsg.ToolCalls[i].ID = fmt.Sprintf("call-%d", loopCallSeq.Add(1))
			}
		}

		// Persist assistant message (with tool_calls & reasoning) and append to live msgs.
		var stepCtxUsage *tx.TurnUsageRecord
		if out.ActiveContextTokens > 0 {
			stepCtxUsage = &tx.TurnUsageRecord{ContextTokens: out.ActiveContextTokens}
		}
		out.LastEntryID = persistAssistantEntry(cfg, assistantMsg, stepCtxUsage, false)
		msgs = append(msgs, assistantMsg)

		// Execute tool batch: read-only calls in parallel, mutating calls serially.
		wd.EnterTool()
		batchResults, paused, hadErr := executeToolBatch(ctx, cfg, toolByName, assistantMsg.ToolCalls, msgs)
		wd.ExitTool()
		invalidArgsTripped := false
		breakerTool := ""
		breakerHint := ""
		for i := range batchResults {
			br := &batchResults[i]
			if br.isInvalidArgs || isInvalidArgsContent(br.content) {
				if invalidArgsTool == br.toolName {
					invalidArgsStreak++
				} else {
					invalidArgsTool = br.toolName
					invalidArgsStreak = 1
				}
				if invalidArgsStreak == 2 {
					if ex := verbatimToolExample(br.toolName); ex != "" && !strings.Contains(br.content, "example: "+ex) {
						br.content += "\nexample: " + ex
					}
				}
				if invalidArgsStreak >= 3 || strings.Contains(br.content, "repeated_validation_error") {
					invalidArgsTripped = true
					breakerTool = br.toolName
					breakerHint = strings.TrimPrefix(strings.TrimSpace(br.content), "[TOOL_ERROR] ")
				}
			} else if !strings.HasPrefix(br.content, "[TOOL_ERROR]") {
				invalidArgsTool = ""
				invalidArgsStreak = 0
			}
			msgs = appendToolResult(cfg, msgs, br.callID, br.toolName, br.content, br.diffPreview)
		}
		if hadErr {
			lastStepHadToolError = true
		}
		if paused != nil {
			wd.Pause()
			paused.CheckpointID = "cp-" + cfg.TurnID
			out.Checkpoint = paused
			return out, nil
		}

		// Repeated [INVALID_ARGS] circuit breaker: after 3 consecutive schema/arg
		// failures on the same tool in one turn, force a clean wrap-up immediately
		// instead of looping 10x and burning hundreds of thousands of tokens.
		// If forced wrap-up succeeds with an honest assistant reply, finish cleanly
		// WITHOUT flashing a scary red EventDoomLoopTriggered banner on the UI!
		if invalidArgsTripped {
			wrapOut, wrapErr := runForcedWrapUpWithReminder(invalidArgsWrapUpReminder)
			if wrapErr != nil || wrapOut == nil || strings.TrimSpace(wrapOut.Text) == "" {
				if breakerHint == "" {
					breakerHint = "repeated_validation_error"
				}
				publishLoopEvent(cfg, control.HarnessEvent{
					Kind:     control.EventDoomLoopTriggered,
					ToolName: breakerTool,
					Error:    breakerHint,
				})
			}
			return wrapOut, wrapErr
		}

		// True mid-turn steering: inject any queued user steering RIGHT NOW
		// before the next LLM step inside this exact same turn.
		drainSteeringIntoTurn(cfg, &msgs)

		// Between-step budget check: if tool/token step budget or maxIter was reached,
		// trigger ONE forced wrap-up call with tools disabled instead of looping on errors.
		if isBudgetExhausted(cfg) || iter == maxIter-1 {
			return runForcedWrapUp()
		}
	}

	return out, nil
}

func isLengthFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens", "incomplete":
		return true
	default:
		return false
	}
}

// isToolChoiceRejectionError reports whether err is an HTTP 400 rejection
// mentioning tool_choice or tools so forced wrap-up can retry once with default
// tool_choice:"auto" and discard any returned tool calls.
func isToolChoiceRejectionError(err error) bool {
	if err == nil {
		return false
	}
	var body string
	var apiErr *modelpkg.APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode != 400 {
			return false
		}
		body = strings.ToLower(apiErr.Body)
	} else {
		msg := strings.ToLower(err.Error())
		if !strings.Contains(msg, "400") {
			return false
		}
		body = msg
	}
	return strings.Contains(body, "tool_choice") || strings.Contains(body, "tools")
}

func isAboveCompactThreshold(cfg LoopConfig, msgs []*schema.Message, lastPromptTokens int) bool {
	if cfg.AboveCompactThreshold != nil {
		return cfg.AboveCompactThreshold(msgs, lastPromptTokens)
	}
	if cfg.ModelProfile != nil {
		limit := cfg.ModelProfile.EffectiveCompactionThreshold()
		if limit > 0 {
			cur := compaction.EstimateRawTokens(msgs, cfg.Instruction)
			if lastPromptTokens > cur {
				cur = lastPromptTokens
			}
			return cur >= limit
		}
	}
	return false
}

func filterValidToolCalls(calls []schema.ToolCall) []schema.ToolCall {
	if len(calls) == 0 {
		return nil
	}
	var valid []schema.ToolCall
	for _, tc := range calls {
		if strings.TrimSpace(tc.Function.Name) == "" {
			continue
		}
		args := strings.TrimSpace(tc.Function.Arguments)
		if args == "" || json.Valid([]byte(args)) {
			valid = append(valid, tc)
			continue
		}
		if repaired, ok := modelpkg.RepairToolArgsJSON(args); ok && json.Valid([]byte(repaired)) {
			tc.Function.Arguments = repaired
			valid = append(valid, tc)
		}
	}
	return valid
}

type batchToolResult struct {
	callID        string
	toolName      string
	content       string
	diffPreview   string
	isInvalidArgs bool
}

func executeToolBatch(
	ctx context.Context,
	cfg LoopConfig,
	toolByName map[string]LoopTool,
	calls []schema.ToolCall,
	msgs []*schema.Message,
) ([]batchToolResult, *LoopCheckpoint, bool) {
	results := make([]batchToolResult, len(calls))
	hadErr := false

	// Partition indices into read-only (parallel) vs mutating/unknown (serial).
	var readIdx, serialIdx []int
	for i, tc := range calls {
		tl, ok := toolByName[tc.Function.Name]
		if ok && tl.ReadOnly {
			readIdx = append(readIdx, i)
		} else {
			serialIdx = append(serialIdx, i)
		}
	}

	if len(readIdx) > 1 {
		var wg sync.WaitGroup
		var errMu sync.Mutex
		for _, idx := range readIdx {
			i := idx
			tc := calls[i]
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, _, isErr := executeSingleTool(ctx, cfg, toolByName, tc)
				results[i] = res
				if isErr {
					errMu.Lock()
					hadErr = true
					errMu.Unlock()
				}
			}()
		}
		wg.Wait()
	} else {
		for _, idx := range readIdx {
			res, _, isErr := executeSingleTool(ctx, cfg, toolByName, calls[idx])
			results[idx] = res
			if isErr {
				hadErr = true
			}
		}
	}

	for pos, idx := range serialIdx {
		tc := calls[idx]
		res, pw, isErr := executeSingleTool(ctx, cfg, toolByName, tc)
		if pw != nil {
			// Save completed results so far into the checkpoint message snapshot.
			snapMsgs := cloneMessages(msgs)
			for j := 0; j < len(calls); j++ {
				if results[j].callID != "" && results[j].toolName != "" {
					snapMsgs = append(snapMsgs, &schema.Message{
						Role:       schema.Tool,
						ToolCallID: results[j].callID,
						ToolName:   results[j].toolName,
						Content:    results[j].content,
					})
				}
			}
			var rem []QueuedToolCall
			for _, remIdx := range serialIdx[pos+1:] {
				rtc := calls[remIdx]
				rem = append(rem, QueuedToolCall{
					ID:        rtc.ID,
					Type:      rtc.Type,
					Name:      rtc.Function.Name,
					Arguments: rtc.Function.Arguments,
				})
			}
			cp := &LoopCheckpoint{
				InterruptID:    fmt.Sprintf("int-%d", loopCallSeq.Add(1)),
				TurnID:         cfg.TurnID,
				SessionID:      cfg.SessionID,
				Pending:        *pw,
				RemainingCalls: rem,
				Messages:       saveMessages(snapMsgs),
			}
			return results[:0], cp, hadErr
		}
		results[idx] = res
		if isErr {
			hadErr = true
		}
	}

	return results, nil, hadErr
}

// executeSingleTool is the ONE unified Tool Middleware path:
// 1) Fix Tool Args JSON repair
// 2) BudgetGuard pre-check
// 3) EventToolStarted
// 4) PrepareWrite + unified ApprovalGate (or Run)
// 5) Automatic post-write SciGraph diagnostics
// 6) EventToolResult + TraceLogger + BudgetGuard.RecordStep + DoomLoopGuard
func executeSingleTool(
	ctx context.Context,
	cfg LoopConfig,
	toolByName map[string]LoopTool,
	tc schema.ToolCall,
) (batchToolResult, *PendingWrite, bool) {
	toolName := tc.Function.Name
	callID := tc.ID
	if callID == "" {
		callID = fmt.Sprintf("call-%d", loopCallSeq.Add(1))
	}
	argsJSON := tc.Function.Arguments
	if repaired, didRepair := modelpkg.RepairToolArgsJSON(argsJSON); didRepair {
		argsJSON = repaired
	}

	tl, ok := toolByName[toolName]
	if !ok && isLegacyComputeAlias(toolName) {
		if computeTool, hasCompute := toolByName["compute"]; hasCompute {
			tl = computeTool
			ok = true
			argsJSON = injectComputeAction(toolName, argsJSON)
		}
	}
	if !ok {
		err := codedErr("UNKNOWN_TOOL", fmt.Sprintf("unknown tool %q", toolName), `use one of the 6 primitives: read, edit, act, eval, delegate, ask_user (call read("scheme://index") or read("help://actions") to discover URIs & actions)`)
		txt, _ := recordToolOutcome(cfg, toolName, callID, argsJSON, time.Now(), "", false, err)
		return batchToolResult{callID: callID, toolName: toolName, content: txt}, nil, true
	}

	// Pre-execution budget guard (e.g. remaining calls inside a multi-tool batch once budget was reached):
	// emit a calm non-error notice so the loop immediately triggers ONE forced wrap-up turn without
	// flooding tool results with BUDGET_EXCEEDED errors.
	if toolName != "ask_user" && isBudgetExhausted(cfg) {
		notice := `{"ok":false,"status":"budget_reached","message":"Step budget reached; wrap up using completed results."}`
		publishLoopEvent(cfg, control.HarnessEvent{
			Kind:       control.EventToolResult,
			ToolName:   toolName,
			CallID:     callID,
			ToolCallID: callID,
			ToolOutput: notice,
			IsError:    false,
		})
		return batchToolResult{callID: callID, toolName: toolName, content: notice}, nil, false
	}

	startTrimArgs := argsJSON
	if len(startTrimArgs) > 4096 {
		startTrimArgs = truncateUTF8Bytes(startTrimArgs, 4096) + "..."
	}
	publishLoopEvent(cfg, control.HarnessEvent{
		Kind:         control.EventToolStarted,
		ToolName:     toolName,
		CallID:       callID,
		ToolCallID:   callID,
		ToolArgsJSON: startTrimArgs,
	})

	start := time.Now()
	if tl.PrepareWrite != nil {
		pw, err := tl.PrepareWrite(ctx, callID, argsJSON)
		if err != nil {
			txt, _ := recordToolOutcome(cfg, toolName, callID, argsJSON, start, "", false, err)
			return batchToolResult{callID: callID, toolName: toolName, content: txt, isInvalidArgs: isInvalidArgsErr(err)}, nil, true
		}
		if pw != nil && pw.BlockedOutput != "" {
			txt, mErr := recordToolOutcome(cfg, toolName, callID, argsJSON, start, pw.BlockedOutput, false, nil)
			return batchToolResult{callID: callID, toolName: toolName, content: txt}, nil, mErr != nil
		}
		if pw != nil {
			mode := ResolveApprovalMode(cfg.ApprovalMode, cfg.AlwaysAskEdit, cfg.AutoApproveEdit)
			skipApproval := false
			switch mode {
			case ApprovalAutoEdit:
				skipApproval = isURIWithinVault(cfg.VaultRoot, pw.URI)
			case ApprovalSessionSmart:
				if cfg.HasSessionGrant != nil {
					key := approvalGrantKey(pw.ToolName, pw.URI)
					if cfg.HasSessionGrant(key) || cfg.HasSessionGrant(approvalGrantKey(pw.ToolName, "")) {
						skipApproval = true
					}
				}
			case ApprovalAskEveryTime:
				skipApproval = false
			}
			if pw.ForceApproval || pw.ToolName == "ask_user" || pw.URI == "ask_user://prompt" {
				skipApproval = false
			}
			if !skipApproval {
				return batchToolResult{}, pw, false
			}
		}
		if pw != nil && tl.CommitWrite != nil {
			outStr, cErr := tl.CommitWrite(ctx, pw)
			if cErr == nil && tl.MutatesDoc {
				outStr = attachPostEditDiagnostics(outStr, cfg.DiagnosePostEdit)
			}
			diffPreview := ""
			if cErr == nil && (tl.MutatesDoc || strings.EqualFold(tl.Name, "edit")) {
				diffPreview = pw.DiffPreview
			}
			txt, mErr := recordToolOutcome(cfg, toolName, callID, argsJSON, start, outStr, cErr == nil && tl.MutatesDoc, cErr, diffPreview)
			return batchToolResult{callID: callID, toolName: toolName, content: txt, diffPreview: diffPreview, isInvalidArgs: isInvalidArgsErr(cErr)}, nil, mErr != nil
		}
	}

	outStr, err := tl.Run(ctx, callID, argsJSON)
	if err == nil && tl.MutatesDoc {
		outStr = attachPostEditDiagnostics(outStr, cfg.DiagnosePostEdit)
	}
	txt, mErr := recordToolOutcome(cfg, toolName, callID, argsJSON, start, outStr, err == nil && tl.MutatesDoc, err)
	return batchToolResult{callID: callID, toolName: toolName, content: txt, isInvalidArgs: isInvalidArgsErr(err)}, nil, mErr != nil
}

// truncateUTF8Bytes truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func extractEvalToolArtifacts(toolName, rawOut string) []control.ToolArtifact {
	if !strings.EqualFold(strings.TrimSpace(toolName), "eval") || strings.TrimSpace(rawOut) == "" {
		return nil
	}
	var res EvalResult
	if err := json.Unmarshal([]byte(rawOut), &res); err != nil || len(res.Artifacts) == 0 {
		return nil
	}
	out := make([]control.ToolArtifact, 0, len(res.Artifacts))
	for _, a := range res.Artifacts {
		if strings.TrimSpace(a.Path) == "" && strings.TrimSpace(a.RelPath) == "" {
			continue
		}
		out = append(out, control.ToolArtifact{
			Path:     a.Path,
			RelPath:  a.RelPath,
			Kind:     a.Kind,
			SizeByte: a.SizeByte,
		})
	}
	return out
}

func extractEvalStdoutSnippet(toolName, rawOut string) string {
	if !strings.EqualFold(strings.TrimSpace(toolName), "eval") || strings.TrimSpace(rawOut) == "" {
		return ""
	}
	var res EvalResult
	if err := json.Unmarshal([]byte(rawOut), &res); err != nil {
		return ""
	}
	s := strings.TrimSpace(res.Stdout)
	if s == "" {
		return ""
	}
	const maxErrStdout = 2048
	if len(s) > maxErrStdout {
		s = truncateUTF8Bytes(s, maxErrStdout) + "\n... [stdout truncated]"
	}
	return s
}

func recordToolOutcome(cfg LoopConfig, toolName, callID, argsJSON string, start time.Time, outStr string, txCommitted bool, err error, diffPreviews ...string) (string, error) {
	durMs := time.Since(start).Milliseconds()
	errCode := ""
	if err != nil {
		errCode = err.Error()
	}
	var artifacts []control.ToolArtifact
	if err == nil {
		artifacts = extractEvalToolArtifacts(toolName, outStr)
	}
	spilled := false
	if err == nil && len(outStr) > compaction.DefaultToolInlineBytes && !isHelpArgsOrOutput(argsJSON, outStr) {
		switch strings.ToLower(strings.TrimSpace(toolName)) {
		case "read", "act", "eval":
			archiver := compaction.FileToolArchiver(cfg.VaultRoot, cfg.SessionID)
			if reduced, didSpill, rerr := compaction.ReduceToolResult(toolName, outStr, compaction.DefaultToolInlineBytes, func(body string) (string, error) {
				return archiver(callID, toolName, body)
			}); rerr == nil && didSpill {
				outStr = reduced
				spilled = true
			}
		}
	}
	trimOut := outStr
	if len(trimOut) > compaction.DefaultToolInlineBytes {
		trimOut = truncateUTF8Bytes(trimOut, compaction.DefaultToolInlineBytes) + "..."
	}
	trimArgs := argsJSON
	if len(trimArgs) > 4096 {
		trimArgs = truncateUTF8Bytes(trimArgs, 4096) + "..."
	}
	trimDiff := ""
	if len(diffPreviews) > 0 {
		trimDiff = strings.TrimSpace(diffPreviews[0])
		if len(trimDiff) > 4096 {
			trimDiff = truncateUTF8Bytes(trimDiff, 4096) + "\n... [diff truncated]"
		}
	}
	publishLoopEvent(cfg, control.HarnessEvent{
		Kind:         control.EventToolResult,
		ToolName:     toolName,
		CallID:       callID,
		ToolCallID:   callID,
		ToolArgsJSON: trimArgs,
		DurationMs:   durMs,
		TxCommitted:  txCommitted,
		DiffPreview:  trimDiff,
		ToolOutput:   trimOut,
		Artifacts:    artifacts,
		Spilled:      spilled,
		IsError:      err != nil,
		Error:        errCode,
	})
	if cfg.Trace != nil {
		_ = cfg.Trace.Record(tx.TraceEvent{
			TurnID:     cfg.TurnID,
			Kind:       "tool",
			ToolName:   toolName,
			DurationMs: durMs,
			IsError:    err != nil,
			ErrorCode:  errCode,
		})
	}
	var finalErr = err
	if cfg.Budget != nil && !strings.EqualFold(strings.TrimSpace(toolName), "ask_user") {
		warn, _ := cfg.Budget.RecordStep(0)
		if warn {
			publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventBudgetWarning, ToolName: toolName})
		}
		// Never discard a completed tool result when step budget is hit; runLoop
		// detects isBudgetExhausted(cfg) between steps and triggers ONE clean wrap-up turn.
	}
	if cfg.Doom != nil {
		tripped, hint := cfg.Doom.Record(toolName, argsJSON, errCode)
		if tripped {
			if !isInvalidArgsErr(err) {
				publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
			}
			finalErr = fmt.Errorf("doom loop circuit breaker: %s", hint)
		}
	}
	if cfg.ValGuard != nil && finalErr == err {
		tripped, hint := cfg.ValGuard.Record(toolName, errCode)
		if tripped {
			// Handled cleanly by runLoop's 3-strike forced wrap-up circuit breaker;
			// EventDoomLoopTriggered is only published if forced wrap-up fails/empties.
			finalErr = fmt.Errorf("%s", hint)
		}
	}
	if cfg.Repeat != nil && finalErr == nil {
		tripped, hint := cfg.Repeat.Record(toolName, argsJSON, false, outStr)
		if tripped {
			publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
			finalErr = fmt.Errorf("%s", hint)
		}
	}
	if finalErr != nil {
		if stdoutSnippet := extractEvalStdoutSnippet(toolName, outStr); stdoutSnippet != "" {
			return fmt.Sprintf("[TOOL_ERROR] %s\nstdout:\n%s", finalErr.Error(), stdoutSnippet), finalErr
		}
		return fmt.Sprintf("[TOOL_ERROR] %s", finalErr.Error()), finalErr
	}
	return outStr, nil
}

func isHelpArgsOrOutput(argsJSON, outStr string) bool {
	if strings.Contains(strings.ToLower(argsJSON), "help://") {
		return true
	}
	trimmed := strings.TrimSpace(outStr)
	if strings.HasPrefix(trimmed, "[help://") {
		return true
	}
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, "help://") {
		var probe struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal([]byte(trimmed), &probe) == nil &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(probe.URI)), "help://") {
			return true
		}
	}
	return false
}

// attachPostEditDiagnostics appends live SciGraph / DiagnoseDocument diagnostics
// onto mutating tool JSON responses (matching omp's post-edit LSP diagnostic loop).
func attachPostEditDiagnostics(outStr string, diagnoseFn func() []aci.DiagnosticItem) string {
	if diagnoseFn == nil || strings.TrimSpace(outStr) == "" {
		return outStr
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(outStr), &obj); err != nil || obj == nil {
		return outStr
	}
	if existing, ok := obj["diagnostics"]; ok && existing != nil {
		return outStr
	}
	diags := diagnoseFn()
	if len(diags) == 0 {
		return outStr
	}
	obj["diagnostics"] = diags
	b, err := json.Marshal(obj)
	if err != nil {
		return outStr
	}
	return string(b)
}

// subTurnTextSeparator returns the minimal newline separator needed so
// non-empty assistant text from a subsequent tool-calling sub-turn begins on a
// clean paragraph boundary (\n\n) instead of gluing Markdown headings onto the
// prior sub-turn's last line.
func subTurnTextSeparator(prev, next string) string {
	trail := 0
	for i := len(prev) - 1; i >= 0 && trail < 2; i-- {
		if prev[i] == '\n' {
			trail++
		} else {
			break
		}
	}
	lead := 0
	for i := 0; i < len(next) && lead < 2; i++ {
		if next[i] == '\n' {
			lead++
		} else {
			break
		}
	}
	switch trail + lead {
	case 0:
		return "\n\n"
	case 1:
		return "\n"
	default:
		return ""
	}
}

func appendSubTurnText(out *LoopOutcome, cfg LoopConfig, delta string, needSep *bool) {
	if delta == "" {
		return
	}
	if needSep != nil && *needSep {
		*needSep = false
		if sep := subTurnTextSeparator(out.Text, delta); sep != "" {
			out.Text += sep
			publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventTextDelta, Text: sep})
		}
	}
	out.Text += delta
	publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventTextDelta, Text: delta})
}

func invokeModelWithOpts(ctx context.Context, m einomodel.ToolCallingChatModel, msgs []*schema.Message, cfg LoopConfig, out *LoopOutcome, turnStart time.Time, wd *control.StreamWatchdog, opts ...einomodel.Option) (*schema.Message, CacheUsageSample, error) {
	var sample CacheUsageSample
	if m == nil {
		return nil, sample, fmt.Errorf("no model configured")
	}
	if cfg.Bus != nil {
		ctx = modelpkg.WithRetryObserver(ctx, func(attempt, maxAttempts int, wait time.Duration, reason string) {
			publishLoopEvent(cfg, control.HarnessEvent{
				Kind:         control.EventRetry,
				RetryAttempt: attempt,
				RetryMax:     maxAttempts,
				RetryWaitMs:  wait.Milliseconds(),
				Text:         reason,
				Error:        reason,
			})
		})
	}
	needSubTurnSep := strings.TrimSpace(out.Text) != ""
	markFirst := func() {
		if out.FirstTokenMs == 0 && !turnStart.IsZero() {
			ms := time.Since(turnStart).Milliseconds()
			if ms <= 0 {
				ms = 1
			}
			out.FirstTokenMs = ms
		}
	}
	recordStepContext := func(stepIn, stepOut, stepCached, stepCacheWrite int) {
		stepCtx := stepIn + stepOut
		if stepCtx <= 0 {
			return
		}
		out.ActiveContextTokens = stepCtx
		if stepIn > 0 {
			out.LastStepPromptTokens = stepIn
		}
		publishLoopEvent(cfg, control.HarnessEvent{
			Kind:             control.EventContextUsage,
			InputTokens:      stepIn,
			OutputTokens:     stepOut,
			CachedTokens:     stepCached,
			CacheWriteTokens: stepCacheWrite,
			ContextTokens:    stepCtx,
		})
	}

	if cfg.EnableStreaming {
		sr, err := m.Stream(ctx, msgs, opts...)
		if err != nil {
			return nil, sample, err
		}
		if sr != nil {
			defer sr.Close()
			var chunks []*schema.Message
			var streamIn, streamCached, streamCacheWrite, streamOut int
			var streamCost float64
			var lastFinish string
			var outFallback fallbackTokenCounter
			var runawayGuard control.RunawayArgsDetector
			var reasoningGuard control.ReasoningLoopDetector
			flushStreamUsage := func(completed bool) {
				hasAPIUsage := streamIn > 0 || streamOut > 0
				if hasAPIUsage {
					out.InputTokens += streamIn
					out.CachedTokens += streamCached
					out.CacheWriteTokens += streamCacheWrite
					out.OutputTokens += streamOut
					if streamCost > 0 {
						out.CostUSD += streamCost
					} else {
						modelID := strings.TrimSpace(out.ResolvedModel)
						if modelID == "" && cfg.ModelProfile != nil {
							modelID = strings.TrimSpace(cfg.ModelProfile.Name)
						}
						if est := modelpkg.EstimateCostUSD(modelID, streamIn, streamCached, streamOut); est > 0 {
							out.CostUSD += est
						}
					}
					sample = CacheUsageSample{
						PromptTokens: streamIn,
						CachedTokens: streamCached,
						CacheWrite:   streamCacheWrite,
					}
					if completed {
						recordStepContext(streamIn, streamOut, streamCached, streamCacheWrite)
					}
					return
				}
				if streamCost > 0 {
					out.CostUSD += streamCost
				}
				if completed && outFallback.tokens() > 0 {
					estIn := estimateMessagesTokensFallback(msgs)
					estOut := outFallback.tokens()
					recordStepContext(estIn, estOut, 0, 0)
				}
			}
			for {
				chunk, rerr := sr.Recv()
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					flushStreamUsage(false)
					return nil, sample, rerr
				}
				if chunk == nil {
					continue
				}
				hasPayload := chunk.Content != "" || chunk.ReasoningContent != "" || len(chunk.ToolCalls) > 0
				if hasPayload {
					markFirst()
					wd.TouchActivity(true)
				}
				if chunk.Content != "" {
					outFallback.add(chunk.Content)
					appendSubTurnText(out, cfg, chunk.Content, &needSubTurnSep)
				}
				if chunk.ReasoningContent != "" {
					outFallback.add(chunk.ReasoningContent)
					out.Reasoning += chunk.ReasoningContent
					publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventThinkingDelta, Text: chunk.ReasoningContent})
					if reasoningGuard.Feed(chunk.ReasoningContent) {
						flushStreamUsage(false)
						return nil, sample, control.ErrReasoningLoop
					}
				}
				for _, tc := range chunk.ToolCalls {
					if tc.Function.Name != "" {
						outFallback.add(tc.Function.Name)
					}
					if tc.Function.Arguments != "" {
						outFallback.add(tc.Function.Arguments)
						if runawayGuard.Feed(tc.Function.Arguments) {
							flushStreamUsage(false)
							return nil, sample, control.ErrRunawayToolArgs
						}
					}
				}
				if chunk.ResponseMeta != nil {
					if chunk.ResponseMeta.FinishReason != "" {
						lastFinish = chunk.ResponseMeta.FinishReason
					}
					if u := chunk.ResponseMeta.Usage; u != nil {
						// Preserve message_start input+cache tokens across Anthropic message_delta
						// frames where PromptTokens is 0 (only output_tokens is sent on delta).
						if u.PromptTokens > 0 {
							streamIn = u.PromptTokens
						}
						if u.PromptTokenDetails.CachedTokens > 0 {
							streamCached = u.PromptTokenDetails.CachedTokens
						}
						if u.PromptTokenDetails.CacheWriteTokens > 0 {
							streamCacheWrite = u.PromptTokenDetails.CacheWriteTokens
						}
						if u.CompletionTokens > 0 {
							streamOut = u.CompletionTokens
						}
					}
				}
				if chunk.Extra != nil {
					if c, ok := chunk.Extra["cost_usd"].(float64); ok && c > 0 {
						streamCost = c
					}
					if p, ok := chunk.Extra["provider"].(string); ok && p != "" {
						out.Provider = p
					}
					if rm, ok := chunk.Extra["resolved_model"].(string); ok && rm != "" {
						out.ResolvedModel = rm
					}
				}
				chunks = append(chunks, chunk)
			}
			flushStreamUsage(true)
			if len(chunks) == 0 {
				return schema.AssistantMessage("", nil), sample, nil
			}
			conc, err := schema.ConcatMessages(chunks)
			if err != nil {
				return nil, sample, err
			}
			if conc.ResponseMeta == nil {
				conc.ResponseMeta = &schema.ResponseMeta{}
			}
			if lastFinish != "" {
				conc.ResponseMeta.FinishReason = lastFinish
			}
			if streamIn > 0 || streamOut > 0 || streamCached > 0 || streamCacheWrite > 0 {
				conc.ResponseMeta.Usage = &schema.TokenUsage{
					PromptTokens:     streamIn,
					CompletionTokens: streamOut,
					TotalTokens:      streamIn + streamOut,
					PromptTokenDetails: schema.PromptTokenDetails{
						CachedTokens:     streamCached,
						CacheWriteTokens: streamCacheWrite,
					},
				}
			}
			return conc, sample, nil
		}
	}

	msg, err := m.Generate(ctx, msgs, opts...)
	if err != nil {
		return nil, sample, err
	}
	if msg == nil {
		return schema.AssistantMessage("", nil), sample, nil
	}
	if msg.Content != "" || msg.ReasoningContent != "" || len(msg.ToolCalls) > 0 {
		markFirst()
	}
	if msg.Content != "" {
		appendSubTurnText(out, cfg, msg.Content, &needSubTurnSep)
	}
	if msg.ReasoningContent != "" {
		out.Reasoning += msg.ReasoningContent
		publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventThinkingDelta, Text: msg.ReasoningContent})
	}
	var stepCost float64
	if msg.Extra != nil {
		if c, ok := msg.Extra["cost_usd"].(float64); ok && c > 0 {
			stepCost = c
		}
		if p, ok := msg.Extra["provider"].(string); ok && p != "" {
			out.Provider = p
		}
		if rm, ok := msg.Extra["resolved_model"].(string); ok && rm != "" {
			out.ResolvedModel = rm
		}
	}
	hasGenUsage := msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil &&
		(msg.ResponseMeta.Usage.PromptTokens > 0 || msg.ResponseMeta.Usage.CompletionTokens > 0)
	if hasGenUsage {
		u := msg.ResponseMeta.Usage
		out.InputTokens += u.PromptTokens
		out.CachedTokens += u.PromptTokenDetails.CachedTokens
		out.CacheWriteTokens += u.PromptTokenDetails.CacheWriteTokens
		out.OutputTokens += u.CompletionTokens
		sample = CacheUsageSample{
			PromptTokens: u.PromptTokens,
			CachedTokens: u.PromptTokenDetails.CachedTokens,
			CacheWrite:   u.PromptTokenDetails.CacheWriteTokens,
		}
		recordStepContext(u.PromptTokens, u.CompletionTokens, u.PromptTokenDetails.CachedTokens, u.PromptTokenDetails.CacheWriteTokens)
		if stepCost <= 0 {
			modelID := strings.TrimSpace(out.ResolvedModel)
			if modelID == "" && cfg.ModelProfile != nil {
				modelID = strings.TrimSpace(cfg.ModelProfile.Name)
			}
			stepCost = modelpkg.EstimateCostUSD(modelID, u.PromptTokens, u.PromptTokenDetails.CachedTokens, u.CompletionTokens)
		}
	} else if msg.Content != "" || msg.ReasoningContent != "" || len(msg.ToolCalls) > 0 {
		var outFallback fallbackTokenCounter
		outFallback.add(msg.Content)
		outFallback.add(msg.ReasoningContent)
		for _, tc := range msg.ToolCalls {
			outFallback.add(tc.Function.Name)
			outFallback.add(tc.Function.Arguments)
		}
		estIn := estimateMessagesTokensFallback(msgs)
		estOut := outFallback.tokens()
		if estIn > 0 || estOut > 0 {
			recordStepContext(estIn, estOut, 0, 0)
		}
	}
	if stepCost > 0 {
		out.CostUSD += stepCost
	}
	return msg, sample, nil
}

type fallbackTokenCounter struct {
	nonASCII int
	ascii    int
}

func (c *fallbackTokenCounter) add(s string) {
	for _, r := range s {
		if r > 0x7f {
			c.nonASCII++
		} else {
			c.ascii++
		}
	}
}

func (c fallbackTokenCounter) tokens() int {
	if c.nonASCII == 0 && c.ascii == 0 {
		return 0
	}
	// ~2 chars/token for CJK/non-ASCII, ~4 chars/token for ASCII prose/code.
	est := (c.nonASCII+1)/2 + (c.ascii+3)/4
	if est < 1 {
		return 1
	}
	return est
}

func estimateMessagesTokensFallback(msgs []*schema.Message) int {
	var c fallbackTokenCounter
	overhead := 0
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		overhead += 4
		c.add(msg.Content)
		c.add(msg.ReasoningContent)
		for _, tc := range msg.ToolCalls {
			c.add(tc.Function.Name)
			c.add(tc.Function.Arguments)
		}
		for _, part := range msg.UserInputMultiContent {
			c.add(part.Text)
			if part.Image != nil {
				overhead += 256
			}
		}
	}
	total := overhead + c.tokens()
	if total < 1 && len(msgs) > 0 {
		return 1
	}
	return total
}

func drainSteeringIntoTurn(cfg LoopConfig, msgs *[]*schema.Message) {
	if cfg.Steering == nil {
		return
	}
	steered := cfg.Steering.Drain()
	if len(steered) == 0 {
		return
	}
	var drained []string
	for _, sm := range steered {
		sm = strings.TrimSpace(sm)
		if sm == "" {
			continue
		}
		drained = append(drained, sm)
		text := "[User Steering] " + sm
		*msgs = append(*msgs, schema.UserMessage(text))
		if cfg.Tree != nil {
			docHash := ""
			if cfg.DocHashFn != nil {
				docHash = cfg.DocHashFn()
			}
			_, _ = cfg.Tree.Append(tx.SessionEntry{
				Kind:        "user",
				Role:        "user",
				Content:     text,
				DisplayText: text,
				DocHash:     docHash,
			})
		}
	}
	if len(drained) > 0 {
		publishLoopEvent(cfg, control.HarnessEvent{
			Kind: control.EventSteeringDrained,
			Text: strings.Join(drained, "\n"),
		})
	}
}

func appendToolResult(cfg LoopConfig, msgs []*schema.Message, callID, toolName, content, diffPreview string) []*schema.Message {
	msgs = append(msgs, &schema.Message{
		Role:       schema.Tool,
		ToolCallID: callID,
		ToolName:   toolName,
		Content:    content,
	})
	if cfg.Tree != nil {
		docHash := ""
		if cfg.DocHashFn != nil {
			docHash = cfg.DocHashFn()
		}
		trimDiff := strings.TrimSpace(diffPreview)
		if len(trimDiff) > 4096 {
			trimDiff = truncateUTF8Bytes(trimDiff, 4096) + "\n... [diff truncated]"
		}
		_, _ = cfg.Tree.Append(tx.SessionEntry{
			Kind:        "tool",
			Role:        "tool",
			ToolCallID:  callID,
			ToolName:    toolName,
			Content:     content,
			DiffPreview: trimDiff,
			DocHash:     docHash,
		})
	}
	return msgs
}

func buildTurnUsageRecord(cfg LoopConfig, out *LoopOutcome, turnStart time.Time) *tx.TurnUsageRecord {
	if out == nil {
		return nil
	}
	durMs := int64(0)
	if !turnStart.IsZero() {
		durMs = time.Since(turnStart).Milliseconds()
		if durMs < 0 {
			durMs = 0
		}
	}
	modelID := strings.TrimSpace(out.ResolvedModel)
	if modelID == "" && cfg.ModelProfile != nil {
		modelID = strings.TrimSpace(cfg.ModelProfile.Name)
	}
	if out.InputTokens == 0 && out.OutputTokens == 0 && out.CachedTokens == 0 && out.CacheWriteTokens == 0 && out.ActiveContextTokens == 0 && out.CostUSD == 0 && out.FirstTokenMs == 0 && durMs == 0 && modelID == "" {
		return nil
	}
	return &tx.TurnUsageRecord{
		InputTokens:      out.InputTokens,
		OutputTokens:     out.OutputTokens,
		CacheReadTokens:  out.CachedTokens,
		CacheWriteTokens: out.CacheWriteTokens,
		ContextTokens:    out.ActiveContextTokens,
		CostUSD:          out.CostUSD,
		FirstTokenMs:     out.FirstTokenMs,
		DurationMs:       durMs,
		ModelID:          modelID,
	}
}

func persistAssistantEntry(cfg LoopConfig, msg *schema.Message, usage *tx.TurnUsageRecord, cancelled bool) string {
	if cfg.Tree == nil || msg == nil {
		return ""
	}
	docHash := ""
	if cfg.DocHashFn != nil {
		docHash = cfg.DocHashFn()
	}
	var tcs []tx.ToolCallRecord
	for _, tc := range msg.ToolCalls {
		tcs = append(tcs, tx.ToolCallRecord{
			ID:        tc.ID,
			Type:      tc.Type,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	id, _ := cfg.Tree.Append(tx.SessionEntry{
		Kind:      "assistant",
		Role:      "assistant",
		Content:   msg.Content,
		Reasoning: msg.ReasoningContent,
		ToolCalls: tcs,
		Cancelled: cancelled,
		Usage:     usage,
		DocHash:   docHash,
	})
	return id
}

func persistCancelledAssistantEntry(cfg LoopConfig, text, reasoning string, out *LoopOutcome, turnStart time.Time) string {
	if cfg.Tree == nil {
		return ""
	}
	msg := schema.AssistantMessage(text, nil)
	msg.ReasoningContent = reasoning
	usage := buildTurnUsageRecord(cfg, out, turnStart)
	if usage != nil {
		// Aborted turns must NEVER serve as active context anchors on reload.
		usage.ContextTokens = 0
	}
	return persistAssistantEntry(cfg, msg, usage, true)
}

func publishLoopEvent(cfg LoopConfig, ev control.HarnessEvent) {
	if cfg.Bus == nil {
		return
	}
	if ev.SessionID == "" {
		ev.SessionID = cfg.SessionID
	}
	if ev.TurnID == "" {
		ev.TurnID = cfg.TurnID
	}
	if ev.ParentTurnID == "" {
		ev.ParentTurnID = cfg.ParentTurnID
	}
	if ev.AgentID == "" {
		ev.AgentID = cfg.AgentID
	}
	cfg.Bus.Publish(ev)
}

func cloneMessages(in []*schema.Message) []*schema.Message {
	out := make([]*schema.Message, len(in))
	for i, m := range in {
		if m != nil {
			cp := *m
			out[i] = &cp
		}
	}
	return out
}

func saveMessages(in []*schema.Message) []SavedMessage {
	out := make([]SavedMessage, 0, len(in))
	for _, m := range in {
		if m == nil {
			continue
		}
		sm := SavedMessage{
			Role:      string(m.Role),
			Content:   m.Content,
			Reasoning: m.ReasoningContent,
			ToolID:    m.ToolCallID,
			ToolName:  m.ToolName,
		}
		for _, tc := range m.ToolCalls {
			sm.ToolCalls = append(sm.ToolCalls, QueuedToolCall{
				ID:        tc.ID,
				Type:      tc.Type,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
		out = append(out, sm)
	}
	return out
}

func restoreMessages(in []SavedMessage) []*schema.Message {
	out := make([]*schema.Message, 0, len(in))
	for _, sm := range in {
		m := &schema.Message{
			Role:             schema.RoleType(sm.Role),
			Content:          sm.Content,
			ReasoningContent: sm.Reasoning,
			ToolCallID:       sm.ToolID,
			ToolName:         sm.ToolName,
		}
		for _, tc := range sm.ToolCalls {
			m.ToolCalls = append(m.ToolCalls, schema.ToolCall{
				ID:       tc.ID,
				Type:     tc.Type,
				Function: schema.FunctionCall{Name: tc.Name, Arguments: tc.Arguments},
			})
		}
		out = append(out, m)
	}
	return out
}

func fromQueuedCalls(in []QueuedToolCall) []schema.ToolCall {
	out := make([]schema.ToolCall, 0, len(in))
	for _, q := range in {
		out = append(out, schema.ToolCall{
			ID:       q.ID,
			Type:     q.Type,
			Function: schema.FunctionCall{Name: q.Name, Arguments: q.Arguments},
		})
	}
	return out
}

func checkpointPath(vaultRoot, sessionID string) string {
	return filepath.Join(vaultRoot, ".asterlab", "sessions", sessionID+".pending.json")
}

func saveLoopCheckpoint(vaultRoot, sessionID string, cp *LoopCheckpoint) error {
	if cp == nil || cp.InterruptID == "" {
		return nil
	}
	p := checkpointPath(vaultRoot, sessionID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func loadLoopCheckpoint(vaultRoot, sessionID string) (*LoopCheckpoint, error) {
	b, err := os.ReadFile(checkpointPath(vaultRoot, sessionID))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(b) == 0 {
		return nil, nil
	}
	var cp LoopCheckpoint
	if err := json.Unmarshal(b, &cp); err != nil {
		return nil, fmt.Errorf("corrupt loop checkpoint file: %w", err)
	}
	return &cp, nil
}

func deleteLoopCheckpoint(vaultRoot, sessionID string) {
	_ = os.Remove(checkpointPath(vaultRoot, sessionID))
}
