package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
}

// LoopOutcome describes the final or suspended state of a runLoop invocation.
type LoopOutcome struct {
	Text               string
	Reasoning          string
	InputTokens        int
	CachedTokens       int
	OutputTokens       int
	CostUSD            float64
	Provider           string
	ResolvedModel      string
	FirstTokenMs       int64
	TotalLatencyMs     int64
	Checkpoint         *LoopCheckpoint                // non-nil when paused awaiting user approval
	MidTurnCompactions []*compaction.CompactionResult // compactions occurred mid-turn for guaranteed persistence
}

// runLoop executes the pure-Go deterministic agent loop modeled on pi-mono's
// agent-loop.ts spine:
//
//	turn_start -> stream LLM (with empty-reply, runaway & reasoning-loop guards) ->
//	parallel read-only tools + serial mutating tools via ONE middleware ->
//	mid-turn SteeringQueue.Drain() -> repeat until stop / approval / budget / abort.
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
	if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System) {
		msgs = append([]*schema.Message{schema.SystemMessage(cfg.Instruction)}, msgs...)
	}

	maxIter := cfg.MaxIterations
	if maxIter <= 0 {
		maxIter = 24
	}
	emptyRetried := false
	streamGuardRetried := false
	lastStepHadToolError := false

	// If resuming from a suspended approval checkpoint, finish the pending write
	// and any remaining tool calls from that batch before the next LLM call.
	if resume != nil {
		msgs = restoreMessages(resume.Messages)
		if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System) {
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
		finalText, middlewareErr := recordToolOutcome(cfg, tl.Name, resume.Pending.CallID, resume.Pending.ArgsJSON, start, resText, approve && resErr == nil && tl.MutatesDoc, resErr)
		if middlewareErr != nil {
			finalText = fmt.Sprintf("[TOOL_ERROR] %s", middlewareErr.Error())
			lastStepHadToolError = true
		}
		msgs = appendToolResult(cfg, msgs, resume.Pending.CallID, tl.Name, finalText)

		if len(resume.RemainingCalls) > 0 {
			rem := fromQueuedCalls(resume.RemainingCalls)
			batchResults, paused, hadErr := executeToolBatch(ctx, cfg, toolByName, rem, msgs)
			for _, br := range batchResults {
				msgs = appendToolResult(cfg, msgs, br.callID, br.toolName, br.content)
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
	}

	for iter := 0; iter < maxIter; iter++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if iter > 0 && cfg.MidTurnCompact != nil {
			if nextMsgs, cres, cerr := cfg.MidTurnCompact(ctx, msgs, out.InputTokens); cerr == nil && len(nextMsgs) > 0 {
				msgs = nextMsgs
				if cfg.Instruction != "" && (len(msgs) == 0 || msgs[0] == nil || msgs[0].Role != schema.System) {
					msgs = append([]*schema.Message{schema.SystemMessage(cfg.Instruction)}, msgs...)
				}
				if cres != nil && cres.SummarizedCount > 0 {
					out.MidTurnCompactions = append(out.MidTurnCompactions, cres)
					if rem := compaction.PostCompactionReminder(cres); rem != "" {
						msgs = append(msgs, schema.UserMessage(rem))
					}
				}
			}
		}
		if cfg.ModelProfile != nil && cfg.ModelProfile.InjectStepReminder && lastStepHadToolError {
			msgs = append(msgs, schema.UserMessage("[Step Reminder] A previous tool call returned an error. Inspect the exact error/diagnostics and correct the parameters before retrying."))
		}
		lastStepHadToolError = false

		wd.ResetForNextStream()
		assistantMsg, err := invokeModel(ctx, boundModel, msgs, cfg, out, turnStart, wd)
		if err != nil {
			if !streamGuardRetried && (err == control.ErrRunawayToolArgs || err == control.ErrReasoningLoop) {
				streamGuardRetried = true
				publishLoopEvent(cfg, control.HarnessEvent{
					Kind:  control.EventDoomLoopTriggered,
					Error: err.Error(),
				})
				msgs = append(msgs, schema.UserMessage("[System] Your previous generation entered a repetitive loop ("+err.Error()+") and was stopped. Emit a concise, non-repetitive response or corrected tool call now."))
				continue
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

		// Empty-reply retry guard: reasoning-only output with empty visible content
		// and zero tool calls retries cleanly once instead of ending empty.
		if modelpkg.IsEmptyReasoningOnlyReply(assistantMsg) && !emptyRetried {
			emptyRetried = true
			msgs = append(msgs, assistantMsg)
			msgs = append(msgs, schema.UserMessage("[System] Your previous reply contained reasoning only with no visible answer or tool call. Please emit your concise final answer or call the needed tool now."))
			continue
		}

		if len(assistantMsg.ToolCalls) == 0 {
			persistAssistantEntry(cfg, assistantMsg)
			return out, nil
		}

		// Persist assistant message (with tool_calls & reasoning) and append to live msgs.
		persistAssistantEntry(cfg, assistantMsg)
		msgs = append(msgs, assistantMsg)

		// Execute tool batch: read-only calls in parallel, mutating calls serially.
		wd.EnterTool()
		batchResults, paused, hadErr := executeToolBatch(ctx, cfg, toolByName, assistantMsg.ToolCalls, msgs)
		wd.ExitTool()
		for _, br := range batchResults {
			msgs = appendToolResult(cfg, msgs, br.callID, br.toolName, br.content)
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

		// True mid-turn steering: inject any queued user steering RIGHT NOW
		// before the next LLM step inside this exact same turn.
		drainSteeringIntoTurn(cfg, &msgs)
	}

	return out, nil
}

type batchToolResult struct {
	callID   string
	toolName string
	content  string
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

	// Pre-execution budget guard.
	if cfg.Budget != nil {
		stats := cfg.Budget.Stats()
		bcfg := cfg.Budget.Config()
		if bcfg.MaxToolSteps > 0 && stats.ToolSteps >= bcfg.MaxToolSteps {
			err := codedErr("BUDGET_EXCEEDED", fmt.Sprintf("tool step budget exhausted: %d/%d steps used", stats.ToolSteps, bcfg.MaxToolSteps), "finish with a concise summary")
			publishLoopEvent(cfg, control.HarnessEvent{
				Kind:       control.EventToolResult,
				ToolName:   toolName,
				CallID:     callID,
				ToolCallID: callID,
				IsError:    true,
				Error:      err.Error(),
			})
			return batchToolResult{callID: callID, toolName: toolName, content: "[TOOL_ERROR] " + err.Error()}, nil, true
		}
		if bcfg.MaxSessionTokens > 0 && stats.SessionTokens >= bcfg.MaxSessionTokens {
			err := codedErr("BUDGET_EXCEEDED", fmt.Sprintf("session token budget exhausted: %d/%d tokens used", stats.SessionTokens, bcfg.MaxSessionTokens), "finish with a concise summary")
			publishLoopEvent(cfg, control.HarnessEvent{
				Kind:       control.EventToolResult,
				ToolName:   toolName,
				CallID:     callID,
				ToolCallID: callID,
				IsError:    true,
				Error:      err.Error(),
			})
			return batchToolResult{callID: callID, toolName: toolName, content: "[TOOL_ERROR] " + err.Error()}, nil, true
		}
	}

	publishLoopEvent(cfg, control.HarnessEvent{
		Kind:       control.EventToolStarted,
		ToolName:   toolName,
		CallID:     callID,
		ToolCallID: callID,
	})

	start := time.Now()
	if tl.PrepareWrite != nil {
		pw, err := tl.PrepareWrite(ctx, callID, argsJSON)
		if err != nil {
			txt, _ := recordToolOutcome(cfg, toolName, callID, argsJSON, start, "", false, err)
			return batchToolResult{callID: callID, toolName: toolName, content: txt}, nil, true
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
			if pw.ForceApproval {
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
			txt, mErr := recordToolOutcome(cfg, toolName, callID, argsJSON, start, outStr, cErr == nil && tl.MutatesDoc, cErr)
			return batchToolResult{callID: callID, toolName: toolName, content: txt}, nil, mErr != nil
		}
	}

	outStr, err := tl.Run(ctx, callID, argsJSON)
	if err == nil && tl.MutatesDoc {
		outStr = attachPostEditDiagnostics(outStr, cfg.DiagnosePostEdit)
	}
	txt, mErr := recordToolOutcome(cfg, toolName, callID, argsJSON, start, outStr, err == nil && tl.MutatesDoc, err)
	return batchToolResult{callID: callID, toolName: toolName, content: txt}, nil, mErr != nil
}

func recordToolOutcome(cfg LoopConfig, toolName, callID, argsJSON string, start time.Time, outStr string, txCommitted bool, err error) (string, error) {
	durMs := time.Since(start).Milliseconds()
	errCode := ""
	if err != nil {
		errCode = err.Error()
	}
	trimOut := outStr
	if len(trimOut) > 8192 {
		trimOut = trimOut[:8192] + "..."
	}
	trimArgs := argsJSON
	if len(trimArgs) > 4096 {
		trimArgs = trimArgs[:4096] + "..."
	}
	publishLoopEvent(cfg, control.HarnessEvent{
		Kind:         control.EventToolResult,
		ToolName:     toolName,
		CallID:       callID,
		ToolCallID:   callID,
		ToolArgsJSON: trimArgs,
		DurationMs:   durMs,
		TxCommitted:  txCommitted,
		ToolOutput:   trimOut,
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
	if cfg.Budget != nil {
		warn, exceeded := cfg.Budget.RecordStep(0)
		if warn {
			publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventBudgetWarning, ToolName: toolName})
		}
		if exceeded && finalErr == nil {
			finalErr = fmt.Errorf("tool step budget exceeded")
		}
	}
	if cfg.Doom != nil {
		tripped, hint := cfg.Doom.Record(toolName, argsJSON, errCode)
		if tripped {
			publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
			finalErr = fmt.Errorf("doom loop circuit breaker: %s", hint)
		}
	}
	if cfg.ValGuard != nil && finalErr == err {
		tripped, hint := cfg.ValGuard.Record(toolName, errCode)
		if tripped {
			publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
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
		return fmt.Sprintf("[TOOL_ERROR] %s", finalErr.Error()), finalErr
	}
	return outStr, nil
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

func invokeModel(ctx context.Context, m einomodel.ToolCallingChatModel, msgs []*schema.Message, cfg LoopConfig, out *LoopOutcome, turnStart time.Time, wd *control.StreamWatchdog) (*schema.Message, error) {
	if m == nil {
		return nil, fmt.Errorf("no model configured")
	}
	markFirst := func() {
		if out.FirstTokenMs == 0 && !turnStart.IsZero() {
			ms := time.Since(turnStart).Milliseconds()
			if ms <= 0 {
				ms = 1
			}
			out.FirstTokenMs = ms
		}
	}

	if cfg.EnableStreaming {
		sr, err := m.Stream(ctx, msgs)
		if err != nil {
			return nil, err
		}
		defer sr.Close()
		var chunks []*schema.Message
		var streamIn, streamCached, streamOut int
		var streamCost float64
		var runawayGuard control.RunawayArgsDetector
		var reasoningGuard control.ReasoningLoopDetector
		for {
			chunk, rerr := sr.Recv()
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return nil, rerr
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
				out.Text += chunk.Content
				publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventTextDelta, Text: chunk.Content})
			}
			if chunk.ReasoningContent != "" {
				out.Reasoning += chunk.ReasoningContent
				publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventThinkingDelta, Text: chunk.ReasoningContent})
				if reasoningGuard.Feed(chunk.ReasoningContent) {
					return nil, control.ErrReasoningLoop
				}
			}
			for _, tc := range chunk.ToolCalls {
				if tc.Function.Arguments != "" && runawayGuard.Feed(tc.Function.Arguments) {
					return nil, control.ErrRunawayToolArgs
				}
			}
			if chunk.ResponseMeta != nil && chunk.ResponseMeta.Usage != nil {
				u := chunk.ResponseMeta.Usage
				streamIn = u.PromptTokens
				streamCached = u.PromptTokenDetails.CachedTokens
				streamOut = u.CompletionTokens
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
		out.InputTokens += streamIn
		out.CachedTokens += streamCached
		out.OutputTokens += streamOut
		out.CostUSD += streamCost
		if len(chunks) == 0 {
			return schema.AssistantMessage("", nil), nil
		}
		conc, err := schema.ConcatMessages(chunks)
		if err != nil {
			return nil, err
		}
		return conc, nil
	}

	msg, err := m.Generate(ctx, msgs)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return schema.AssistantMessage("", nil), nil
	}
	if msg.Content != "" || msg.ReasoningContent != "" || len(msg.ToolCalls) > 0 {
		markFirst()
	}
	if msg.Content != "" {
		out.Text += msg.Content
		publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventTextDelta, Text: msg.Content})
	}
	if msg.ReasoningContent != "" {
		out.Reasoning += msg.ReasoningContent
		publishLoopEvent(cfg, control.HarnessEvent{Kind: control.EventThinkingDelta, Text: msg.ReasoningContent})
	}
	if msg.ResponseMeta != nil && msg.ResponseMeta.Usage != nil {
		u := msg.ResponseMeta.Usage
		out.InputTokens += u.PromptTokens
		out.CachedTokens += u.PromptTokenDetails.CachedTokens
		out.OutputTokens += u.CompletionTokens
	}
	if msg.Extra != nil {
		if c, ok := msg.Extra["cost_usd"].(float64); ok && c > 0 {
			out.CostUSD += c
		}
		if p, ok := msg.Extra["provider"].(string); ok && p != "" {
			out.Provider = p
		}
		if rm, ok := msg.Extra["resolved_model"].(string); ok && rm != "" {
			out.ResolvedModel = rm
		}
	}
	return msg, nil
}

func drainSteeringIntoTurn(cfg LoopConfig, msgs *[]*schema.Message) {
	if cfg.Steering == nil {
		return
	}
	steered := cfg.Steering.Drain()
	if len(steered) == 0 {
		return
	}
	for _, sm := range steered {
		sm = strings.TrimSpace(sm)
		if sm == "" {
			continue
		}
		text := "[User Steering] " + sm
		*msgs = append(*msgs, schema.UserMessage(text))
		if cfg.Tree != nil {
			docHash := ""
			if cfg.DocHashFn != nil {
				docHash = cfg.DocHashFn()
			}
			_, _ = cfg.Tree.Append(tx.SessionEntry{
				Kind:    "user",
				Role:    "user",
				Content: text,
				DocHash: docHash,
			})
		}
	}
}

func appendToolResult(cfg LoopConfig, msgs []*schema.Message, callID, toolName, content string) []*schema.Message {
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
		_, _ = cfg.Tree.Append(tx.SessionEntry{
			Kind:       "tool",
			Role:       "tool",
			ToolCallID: callID,
			ToolName:   toolName,
			Content:    content,
			DocHash:    docHash,
		})
	}
	return msgs
}

func persistAssistantEntry(cfg LoopConfig, msg *schema.Message) {
	if cfg.Tree == nil || msg == nil {
		return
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
	_, _ = cfg.Tree.Append(tx.SessionEntry{
		Kind:      "assistant",
		Role:      "assistant",
		Content:   msg.Content,
		Reasoning: msg.ReasoningContent,
		ToolCalls: tcs,
		DocHash:   docHash,
	})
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
