package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type SessionConfig struct {
	VaultRoot                string
	SessionID                string
	DocID                    string
	Goal                     string
	Model                    einomodel.ToolCallingChatModel
	Doc                      *tx.LiveDocument
	Gate                     *tx.HarnessGate
	Router                   *source.Router
	Skills                   *skills.Registry
	MCP                      *mcp.Registry
	MaxMessagesBeforeCompact int // default 12
	EnableStreaming          bool
}

type ApprovalRequest struct {
	InterruptID  string
	URI          string
	ExpectedHash string
	DiffPreview  string
}

type TurnResult struct {
	TurnID          string
	Text            string
	Reasoning       string
	PendingApproval *ApprovalRequest
	Compacted       bool
	InputTokens     int
	CachedTokens    int
	OutputTokens    int
}

type Session struct {
	Config    SessionConfig
	Harness   *ScientificHarness
	Workspace *WorkspaceLedger

	mu       sync.Mutex
	cancelFn context.CancelFunc
	lastCPID string
}

func newTurnID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "turn-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("turn-%d", time.Now().UnixNano())
}

func OpenSession(ctx context.Context, cfg SessionConfig) (*Session, error) {
	if cfg.MaxMessagesBeforeCompact == 0 {
		cfg.MaxMessagesBeforeCompact = 12
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "default"
	}
	if cfg.Gate != nil {
		if _, err := cfg.Gate.Recover(); err != nil {
			return nil, err
		}
	}
	wl, err := OpenWorkspaceLedger(cfg.VaultRoot, cfg.DocID, cfg.Goal)
	if err != nil {
		return nil, err
	}
	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: cfg.VaultRoot,
		SessionID: cfg.SessionID,
		Model:     cfg.Model,
		Doc:       cfg.Doc,
		Gate:      cfg.Gate,
		Router:    cfg.Router,
		Skills:    cfg.Skills,
		MCP:       cfg.MCP,
	})
	if err != nil {
		return nil, err
	}
	return &Session{Config: cfg, Harness: h, Workspace: wl}, nil
}

func (s *Session) publish(ev control.HarnessEvent) {
	if s.Harness != nil && s.Harness.Bus != nil {
		s.Harness.Bus.Publish(ev)
	}
}

func (s *Session) docHash() string {
	if s.Config.Doc != nil {
		return s.Config.Doc.DiskHash
	}
	return ""
}

// consume drains an ADK iterator, publishing deltas and collecting text/tokens.
// Returns the result (with PendingApproval set when paused) and ctxErr non-nil
// when the run failed/cancelled.
func (s *Session) consume(turnCtx context.Context, iter *adk.AsyncIterator[*adk.AgentEvent], res *TurnResult) error {
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev == nil {
			continue
		}
		if ev.Err != nil {
			return ev.Err
		}
		if mv := messageVariant(ev); mv != nil {
			if msg, err := mv.GetMessage(); err == nil && msg != nil && isAssistantVariant(mv, msg) {
				if msg.Content != "" {
					res.Text += msg.Content
					s.publish(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: res.TurnID, Text: msg.Content})
				}
				if msg.ReasoningContent != "" {
					res.Reasoning += msg.ReasoningContent
					s.publish(control.HarnessEvent{Kind: control.EventThinkingDelta, TurnID: res.TurnID, Text: msg.ReasoningContent})
				}
				if u := tokenUsage(msg); u != nil {
					res.InputTokens += u.PromptTokens
					res.CachedTokens += u.PromptTokenDetails.CachedTokens
					res.OutputTokens += u.CompletionTokens
				}
			}
		}
		if id := ExtractToolInterruptID(ev); id != "" {
			appr := &ApprovalRequest{InterruptID: id}
			if info := editPromptInfo(ev); info != nil {
				appr.URI = info.URI
				appr.ExpectedHash = info.ExpectedHash
				appr.DiffPreview = info.DiffPreview
			}
			res.PendingApproval = appr
			s.publish(control.HarnessEvent{
				Kind:        control.EventApprovalRequired,
				TurnID:      res.TurnID,
				InterruptID: id,
				DiffPreview: appr.DiffPreview,
			})
			break
		}
	}
	return nil
}

func messageVariant(ev *adk.AgentEvent) *adk.TypedMessageVariant[*schema.Message] {
	if ev == nil || ev.Output == nil || ev.Output.MessageOutput == nil {
		return nil
	}
	return ev.Output.MessageOutput
}

func isAssistantVariant(mv *adk.TypedMessageVariant[*schema.Message], msg *schema.Message) bool {
	if mv.IsStreaming {
		return mv.Role == schema.Assistant
	}
	return msg.Role == schema.Assistant
}

func tokenUsage(msg *schema.Message) *schema.TokenUsage {
	if msg == nil || msg.ResponseMeta == nil {
		return nil
	}
	return msg.ResponseMeta.Usage
}

func editPromptInfo(ev *adk.AgentEvent) *EditPromptInfo {
	if ev == nil || ev.Action == nil || ev.Action.Interrupted == nil || len(ev.Action.Interrupted.InterruptContexts) == 0 {
		return nil
	}
	for c := ev.Action.Interrupted.InterruptContexts[0]; c != nil; c = c.Parent {
		if info, ok := c.Info.(*EditPromptInfo); ok {
			return info
		}
	}
	return nil
}

func reconstructMessages(entries []tx.SessionEntry) []*schema.Message {
	var msgs []*schema.Message
	for _, e := range entries {
		switch {
		case e.Kind == "user" || e.Role == "user":
			msgs = append(msgs, schema.UserMessage(e.Content))
		case e.Kind == "assistant" || e.Role == "assistant":
			msgs = append(msgs, schema.AssistantMessage(e.Content, nil))
		case e.Role == "system":
			msgs = append(msgs, schema.SystemMessage(e.Content))
		case e.Role == "tool":
			msgs = append(msgs, &schema.Message{Role: schema.Tool, Content: e.Content})
		default:
			// branch / compaction / doc_snapshot control records are not model turns.
		}
	}
	return msgs
}

func (s *Session) Send(ctx context.Context, userText string, focusStep string) (*TurnResult, error) {
	turnID := newTurnID()
	res := &TurnResult{TurnID: turnID}

	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind: "user", Role: "user", Content: userText, DocHash: s.docHash(),
	}); err != nil {
		return nil, err
	}
	lineage, err := s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
	if err != nil {
		return nil, err
	}
	msgs := reconstructMessages(lineage)

	if s.Config.MaxMessagesBeforeCompact > 0 && len(msgs) > s.Config.MaxMessagesBeforeCompact {
		out, err := s.Harness.CompactHistory(ctx, msgs, s.Workspace, nil)
		if err != nil {
			return nil, err
		}
		msgs = out.Messages
		res.Compacted = true
		s.publish(control.HarnessEvent{Kind: control.EventContextCompacted, TurnID: turnID})
		summary := fmt.Sprintf("compacted %d message(s)", out.SummarizedCount)
		if _, err := s.Harness.Tree.Append(tx.SessionEntry{
			Kind: "compaction", Role: "system", Content: summary, DocHash: s.docHash(),
		}); err != nil {
			return nil, err
		}
	}

	// Hot tail + drained steering go on the last user message only; the static
	// prefix (instruction) is never touched.
	tail, _, err := BuildTailReminder(s.Workspace, s.Config.Doc, focusStep)
	if err != nil {
		return nil, err
	}
	var suffix strings.Builder
	suffix.WriteString("\n" + tail)
	if s.Harness.Steering != nil {
		for _, m := range s.Harness.Steering.Drain() {
			suffix.WriteString("\n" + m)
		}
	}
	msgs = appendToLastUser(msgs, suffix.String())

	turnCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancelFn = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		if s.cancelFn != nil {
			s.cancelFn = nil
		}
		s.mu.Unlock()
	}()

	cpID := "cp-" + turnID
	s.publish(control.HarnessEvent{Kind: control.EventTurnStarted, TurnID: turnID})
	start := time.Now()
	iter := s.Harness.Runner.Run(turnCtx, msgs, adk.WithCheckPointID(cpID))
	runErr := s.consume(turnCtx, iter, res)

	if res.PendingApproval != nil {
		s.mu.Lock()
		s.lastCPID = cpID
		s.mu.Unlock()
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "llm", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
		})
		return res, nil
	}
	if runErr != nil {
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "llm", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
			IsError: true, ErrorCode: runErr.Error(),
		})
		if turnCtx.Err() != nil {
			s.publish(control.HarnessEvent{Kind: control.EventTurnCancelled, TurnID: turnID, Error: runErr.Error()})
		} else {
			s.publish(control.HarnessEvent{Kind: control.EventError, TurnID: turnID, Error: runErr.Error()})
		}
		return res, runErr
	}

	_ = s.Harness.Trace.Record(tx.TraceEvent{
		Kind: "llm", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
		InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
	})
	s.publish(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: turnID})
	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind: "assistant", Role: "assistant", Content: res.Text, DocHash: s.docHash(),
	}); err != nil {
		return nil, err
	}
	return res, nil
}

func appendToLastUser(msgs []*schema.Message, suffix string) []*schema.Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Role == schema.User {
			cp := *msgs[i]
			cp.Content += suffix
			msgs[i] = &cp
			return msgs
		}
	}
	return append(msgs, schema.UserMessage(suffix))
}

func (s *Session) RespondApproval(ctx context.Context, interruptID string, approved bool) (*TurnResult, error) {
	s.mu.Lock()
	cpID := s.lastCPID
	s.mu.Unlock()
	if cpID == "" {
		return nil, fmt.Errorf("no pending approval to resume")
	}
	turnID := newTurnID()
	res := &TurnResult{TurnID: turnID}
	start := time.Now()

	iter, err := s.Harness.Runner.ResumeWithParams(ctx, cpID, &adk.ResumeParams{
		Targets: map[string]any{interruptID: &ApprovalDecision{Approved: approved}},
	})
	if err != nil {
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			IsError: true, ErrorCode: err.Error(),
		})
		s.publish(control.HarnessEvent{Kind: control.EventError, TurnID: turnID, Error: err.Error()})
		return nil, err
	}
	s.publish(control.HarnessEvent{Kind: control.EventTurnStarted, TurnID: turnID})
	runErr := s.consume(ctx, iter, res)

	if res.PendingApproval != nil {
		// Paused again on a further interrupt; checkpoint stays resumable.
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
		})
		return res, nil
	}
	if runErr != nil {
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
			IsError: true, ErrorCode: runErr.Error(),
		})
		if ctx.Err() != nil {
			s.publish(control.HarnessEvent{Kind: control.EventTurnCancelled, TurnID: turnID, Error: runErr.Error()})
		} else {
			s.publish(control.HarnessEvent{Kind: control.EventError, TurnID: turnID, Error: runErr.Error()})
		}
		return res, runErr
	}

	_ = s.Harness.Trace.Record(tx.TraceEvent{
		Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
		InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
	})
	s.mu.Lock()
	s.lastCPID = ""
	s.mu.Unlock()
	s.publish(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: turnID})
	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind: "assistant", Role: "assistant", Content: res.Text, DocHash: s.docHash(),
	}); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Session) Steer(msg string) {
	if s.Harness != nil && s.Harness.Steering != nil {
		s.Harness.Steering.Push(msg)
	}
}

func (s *Session) Cancel() {
	s.mu.Lock()
	fn := s.cancelFn
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *Session) Branch(fromEntryID, label string) (string, error) {
	return s.Harness.Tree.Branch(fromEntryID, label)
}

func (s *Session) Rewind(toEntryID string) error {
	return s.Harness.Tree.Rewind(toEntryID)
}

func (s *Session) History() ([]tx.SessionEntry, error) {
	return s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
}

func (s *Session) TraceSummary() (tx.TraceSummary, error) {
	return s.Harness.Trace.Summarize()
}

func (s *Session) Close() {
	s.Cancel()
	s.mu.Lock()
	s.lastCPID = ""
	s.cancelFn = nil
	s.mu.Unlock()
	if s.Harness != nil && s.Harness.Bus != nil {
		s.Harness.Bus.Close()
	}
}
