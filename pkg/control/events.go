package control

import (
	"sync"
	"time"
)

// EventKind identifies the kind of a HarnessEvent (design §3.1).
type EventKind string

const (
	EventTurnStarted       EventKind = "TurnStarted"
	EventTextDelta         EventKind = "TextDelta"
	EventThinkingDelta     EventKind = "ThinkingDelta"
	EventToolStarted       EventKind = "ToolStarted"
	EventToolResult        EventKind = "ToolResult"
	EventApprovalRequired  EventKind = "ApprovalRequired"
	EventApprovalResolved  EventKind = "ApprovalResolved"
	EventContextCompacted  EventKind = "ContextCompacted"
	EventBudgetWarning     EventKind = "BudgetWarning"
	EventDoomLoopTriggered EventKind = "DoomLoopTriggered"
	EventTurnCompleted     EventKind = "TurnCompleted"
	EventTurnCancelled     EventKind = "TurnCancelled"
	EventError             EventKind = "Error"
	EventSceneUpdated       EventKind = "SceneUpdated"
	EventLedgerUpdated      EventKind = "LedgerUpdated"
	EventDraftWidgetUpdated EventKind = "DraftWidgetUpdated"
	EventSubagentProgress   EventKind = "SubagentProgress"
	EventRetry              EventKind = "Retry"
	EventSteeringDrained    EventKind = "SteeringDrained"
	EventContextUsage       EventKind = "ContextUsage"
)

// IsControlEvent reports whether ev is a lifecycle/control event that must
// never be silently dropped under high streaming-delta traffic.
func (ev HarnessEvent) IsControlEvent() bool {
	switch ev.Kind {
	case EventTextDelta, EventThinkingDelta:
		return false
	default:
		return true
	}
}

// HarnessEvent is the single strong-typed event stream consumed by UI (§3.1).
// Fields not relevant to a Kind stay at their zero value.
type HarnessEvent struct {
	Kind          EventKind
	TurnID        string
	EntryID       string `json:"entry_id,omitempty"`      // SessionTree entry ID (TurnStarted/TurnCompleted/TurnCancelled)
	UserEntryID   string `json:"user_entry_id,omitempty"` // SessionTree user entry ID for the current turn
	ParentTurnID  string // SubagentProgress / delegated tool attribution
	AgentID       string // Subagent run identifier (agent://<id>)
	Text          string // TextDelta / ThinkingDelta / SubagentProgress / Retry / SteeringDrained payload
	ToolName            string   // ToolStarted / ToolResult / SubagentProgress
	CallID              string   // ToolStarted / ToolResult: unique tool execution ID
	ToolCallID          string   `json:"tool_call_id,omitempty"` // Alias matching CallID for exact parallel matching
	ToolArgsJSON        string   // ToolResult: serialized tool input arguments (optional)
	DurationMs          int64    `json:"duration_ms,omitempty"`           // ToolResult / TurnCompleted: execution wall time in milliseconds
	FirstTokenMs        int64    `json:"first_token_ms,omitempty"`        // TurnCompleted: time to first token in milliseconds
	CostUSD             float64  `json:"cost_usd,omitempty"`              // TurnCompleted: estimated turn cost in USD
	InputTokens         int      `json:"input_tokens,omitempty"`          // TurnCompleted / SubagentProgress (cumulative billing input)
	OutputTokens        int      `json:"output_tokens,omitempty"`         // TurnCompleted / SubagentProgress (cumulative billing output)
	CachedTokens        int      `json:"cached_tokens,omitempty"`         // TurnCompleted: prompt cache read tokens
	CacheWriteTokens    int      `json:"cache_write_tokens,omitempty"`    // TurnCompleted: prompt cache write tokens
	ContextTokens       int      `json:"context_tokens,omitempty"`        // ContextUsage / TurnCompleted: active context occupancy of latest non-aborted API step
	RetryAttempt        int      `json:"retry_attempt,omitempty"`         // EventRetry: 1-based retry attempt number
	RetryMax            int      `json:"retry_max,omitempty"`             // EventRetry: maximum retry attempts
	RetryWaitMs         int64    `json:"retry_wait_ms,omitempty"`         // EventRetry: backoff duration before next attempt in ms
	TaskTitle           string   `json:"task_title,omitempty"`            // SubagentProgress: subagent task title
	StepLabel           string   `json:"step_label,omitempty"`            // SubagentProgress: current subagent step label
	ToolStepsUsed       int      `json:"tool_steps_used,omitempty"`       // SubagentProgress: tool steps consumed so far
	ElapsedMs           int64    `json:"elapsed_ms,omitempty"`            // SubagentProgress: elapsed wall time in ms
	DeltaText           string   `json:"delta_text,omitempty"`            // SubagentProgress: streaming assistant text delta
	DeltaReasoning      string   `json:"delta_reasoning,omitempty"`       // SubagentProgress: streaming thinking delta
	Done                bool     `json:"done,omitempty"`                  // SubagentProgress: true when subagent reached terminal state
	Cancelled           bool     `json:"cancelled,omitempty"`             // SubagentProgress / TurnCancelled: true if cancelled
	TxCommitted         bool     `json:"tx_committed,omitempty"`          // ToolResult: true when atomic document tx committed
	TxAffectedIDs       []string `json:"tx_affected_ids,omitempty"`       // ToolResult: module/object IDs affected by tx
	SourceID            string   // ToolResult provenance (e.g. source://ref-xxx)
	SourceLabel         string   // ToolResult human-readable provenance label
	SourceURI           string   // ToolResult canonical provenance URI
	IsError             bool     // ToolResult / SubagentProgress failed
	Spilled             bool     `json:"spilled,omitempty"`               // ToolResult payload overflowed to disk
	CompactedCount      int      `json:"compacted_count,omitempty"`       // ContextCompacted: number of messages compacted
	PreservedInvariants []string `json:"preserved_invariants,omitempty"`  // ContextCompacted: anchored L1 invariants preserved
	InterruptID         string   // ApprovalRequired / ApprovalResolved: checkpoint/interrupt to resume
	URI                 string   `json:"uri,omitempty"`            // ApprovalRequired / ApprovalResolved: target resource URI (e.g. asterml://current, ask_user://prompt)
	ForceApproval       bool     `json:"force_approval,omitempty"` // ApprovalRequired: irreversible/destructive op forbidding session grant
	Approved            bool     `json:"approved,omitempty"`       // ApprovalResolved: whether the pending interrupt was approved or declined
	DiffPreview         string   // ApprovalRequired / ToolResult: diff preview
	Error               string   // EventError / actionable tool error text
	Timestamp           string   // RFC3339Nano; filled by Publish when empty
	SessionID           string   // Session identifier for explicit scene/turn attribution
	SceneID             string   // SceneUpdated: scene identifier
	SceneRevision       uint64   // SceneUpdated: monotonic authoritative scene revision
	SceneJSON           string   // SceneUpdated: recomposable evaluated scene snapshot JSON
	LedgerJSON          string   // LedgerUpdated: serialized WorkspaceLedger JSON
	DraftID             string   // DraftWidgetUpdated: session-scoped trial widget ID
	DraftComponent      string   // DraftWidgetUpdated: SC component / widget kind
	DraftStatus         string   // DraftWidgetUpdated: draft | draft_waiting_input | committed | blocked
	DraftPayloadJSON    string   // DraftWidgetUpdated: serialized DraftWidget JSON
	DraftAsterML        string   // DraftWidgetUpdated: preview AsterML snippet
	DraftCommitted      bool     // DraftWidgetUpdated: true only after explicit user/document commit
	ToolOutput          string   // ToolResult / SubagentProgress: compact tool output summary (optional)
	Artifacts           []ToolArtifact `json:"artifacts,omitempty"` // ToolResult: side-channel media/report artifacts produced by eval
}

// ToolArtifact describes a side-channel file artifact produced by a tool (e.g. eval plots).
type ToolArtifact struct {
	Path     string `json:"path"`
	RelPath  string `json:"rel_path"`
	Kind     string `json:"kind"` // image | svg | pdf | html | data
	SizeByte int64  `json:"size_bytes"`
}

type subscriber struct {
	ch       chan HarnessEvent
	mu       sync.Mutex
	ctrlQ    []HarnessEvent
	pumpOn   bool
	closed   bool
	unsubbed bool
	wake     chan struct{}
}

func (s *subscriber) deliver(ev HarnessEvent) {
	if !ev.IsControlEvent() {
		// Fast non-blocking path: high-frequency stream deltas may drop
		// when a slow consumer lags so the harness loop never stalls.
		s.mu.Lock()
		if s.closed || s.unsubbed {
			s.mu.Unlock()
			return
		}
		select {
		case s.ch <- ev:
		default:
		}
		s.mu.Unlock()
		return
	}

	// Reliable control channel: never silently drop lifecycle/control events.
	s.mu.Lock()
	if s.closed || s.unsubbed {
		s.mu.Unlock()
		return
	}
	if len(s.ctrlQ) == 0 {
		select {
		case s.ch <- ev:
			s.mu.Unlock()
			return
		default:
		}
	}
	s.ctrlQ = append(s.ctrlQ, ev)
	if !s.pumpOn {
		s.pumpOn = true
		go s.pump()
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *subscriber) pump() {
	for {
		s.mu.Lock()
		if s.unsubbed {
			s.ctrlQ = nil
			s.pumpOn = false
			close(s.ch)
			s.mu.Unlock()
			return
		}
		if len(s.ctrlQ) == 0 {
			if s.closed {
				s.pumpOn = false
				close(s.ch)
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			<-s.wake
			continue
		}
		ev := s.ctrlQ[0]
		s.mu.Unlock()

		// Wait until either the subscriber reads or unsubscribes.
		// Using a short spin-check against s.unsubbed prevents leaking the pump
		// goroutine if a caller unsubscribes while blocked on send.
		sent := false
		for !sent {
			select {
			case s.ch <- ev:
				sent = true
			case <-s.wake:
				s.mu.Lock()
				if s.unsubbed {
					s.ctrlQ = nil
					s.pumpOn = false
					close(s.ch)
					s.mu.Unlock()
					return
				}
				s.mu.Unlock()
			case <-time.After(10 * time.Millisecond):
				s.mu.Lock()
				if s.unsubbed {
					s.ctrlQ = nil
					s.pumpOn = false
					close(s.ch)
					s.mu.Unlock()
					return
				}
				s.mu.Unlock()
			}
		}

		s.mu.Lock()
		if len(s.ctrlQ) > 0 {
			s.ctrlQ = s.ctrlQ[1:]
		}
		s.mu.Unlock()
	}
}

func (s *subscriber) finish(unsub bool) {
	s.mu.Lock()
	if unsub {
		if s.unsubbed {
			s.mu.Unlock()
			return
		}
		s.unsubbed = true
		s.ctrlQ = nil
	} else {
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.closed = true
	}
	if !s.pumpOn {
		if !s.unsubbed || unsub {
			s.unsubbed = true
			close(s.ch)
		}
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// EventBus is a dual-channel thread-safe fan-out bus.
// High-frequency streaming deltas (TextDelta/ThinkingDelta) are non-blocking
// and droppable for slow subscribers. Control/lifecycle events (ApprovalRequired,
// ToolStarted, ToolResult, DraftWidgetUpdated, TurnCompleted, Error, etc.) are
// queued and delivered reliably in FIFO order without silent drops.
type EventBus struct {
	mu     sync.Mutex
	subs   map[chan HarnessEvent]*subscriber
	closed bool
}

func NewEventBus() *EventBus {
	return &EventBus{subs: make(map[chan HarnessEvent]*subscriber)}
}

// Subscribe registers a buffered channel and returns it plus an idempotent
// unsubscribe func. After Close it returns an already-closed channel.
func (b *EventBus) Subscribe(bufSize int) (<-chan HarnessEvent, func()) {
	if bufSize < 0 {
		bufSize = 0
	}
	ch := make(chan HarnessEvent, bufSize)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	if b.subs == nil {
		b.subs = make(map[chan HarnessEvent]*subscriber)
	}
	sub := &subscriber{ch: ch, wake: make(chan struct{}, 1)}
	b.subs[ch] = sub
	b.mu.Unlock()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			s, ok := b.subs[ch]
			if ok {
				delete(b.subs, ch)
			}
			b.mu.Unlock()
			if ok && s != nil {
				s.finish(true)
			}
		})
	}
	return ch, unsub
}

// Publish fans ev out without blocking; delta events for full buffers may drop,
// while control events are reliably buffered in FIFO order per subscriber.
func (b *EventBus) Publish(ev HarnessEvent) {
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().Format(time.RFC3339Nano)
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	subs := make([]*subscriber, 0, len(b.subs))
	for _, s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()
	for _, s := range subs {
		s.deliver(ev)
	}
}

// Close closes every subscriber channel after flushing any queued control events. Idempotent.
func (b *EventBus) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	subs := make([]*subscriber, 0, len(b.subs))
	for _, s := range b.subs {
		subs = append(subs, s)
	}
	b.subs = make(map[chan HarnessEvent]*subscriber)
	b.mu.Unlock()
	for _, s := range subs {
		s.finish(false)
	}
}
