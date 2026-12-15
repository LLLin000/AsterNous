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
	EventContextCompacted  EventKind = "ContextCompacted"
	EventBudgetWarning     EventKind = "BudgetWarning"
	EventDoomLoopTriggered EventKind = "DoomLoopTriggered"
	EventTurnCompleted     EventKind = "TurnCompleted"
	EventTurnCancelled     EventKind = "TurnCancelled"
	EventError             EventKind = "Error"
	EventSceneUpdated       EventKind = "SceneUpdated"
	EventLedgerUpdated      EventKind = "LedgerUpdated"
	EventDraftWidgetUpdated EventKind = "DraftWidgetUpdated"
)

// HarnessEvent is the single strong-typed event stream consumed by UI (§3.1).
// Fields not relevant to a Kind stay at their zero value.
type HarnessEvent struct {
	Kind          EventKind
	TurnID        string
	Text          string // TextDelta / ThinkingDelta payload
	ToolName      string // ToolStarted / ToolResult
	CallID        string // ToolStarted / ToolResult: unique tool execution ID
	ToolArgsJSON  string // ToolResult: serialized tool input arguments (optional)
	DurationMs    int64  // ToolResult: execution wall time in milliseconds
	TxCommitted   bool   // ToolResult: true when atomic document tx committed
	TxAffectedIDs []string // ToolResult: module/object IDs affected by tx
	SourceID      string // ToolResult provenance (e.g. source://ref-xxx)
	SourceLabel   string // ToolResult human-readable provenance label
	SourceURI     string // ToolResult canonical provenance URI
	IsError       bool   // ToolResult failed
	Spilled       bool   // ToolResult payload overflowed to disk
	InterruptID   string // ApprovalRequired: checkpoint/interrupt to resume
	DiffPreview   string // ApprovalRequired: pending diff preview
	Error         string // EventError / actionable tool error text
	Timestamp     string // RFC3339Nano; filled by Publish when empty
	SessionID     string // Session identifier for explicit scene/turn attribution
	SceneID       string // SceneUpdated: scene identifier
	SceneRevision    uint64 // SceneUpdated: monotonic authoritative scene revision
	SceneJSON        string // SceneUpdated: recomposable evaluated scene snapshot JSON
	LedgerJSON       string // LedgerUpdated: serialized WorkspaceLedger JSON
	DraftID          string // DraftWidgetUpdated: session-scoped trial widget ID
	DraftComponent   string // DraftWidgetUpdated: SC component / widget kind
	DraftStatus      string // DraftWidgetUpdated: draft | draft_waiting_input | committed | blocked
	DraftPayloadJSON string // DraftWidgetUpdated: serialized DraftWidget JSON
	DraftAsterML     string // DraftWidgetUpdated: preview AsterML snippet
	DraftCommitted   bool   // DraftWidgetUpdated: true only after explicit user/document commit
	ToolOutput       string // ToolResult: compact tool output summary (optional)
}

// EventBus is a thread-safe fan-out bus. Publish never blocks: a slow
// subscriber drops the event instead of stalling the harness loop.
type EventBus struct {
	mu     sync.Mutex
	subs   map[chan HarnessEvent]struct{}
	closed bool
}

func NewEventBus() *EventBus {
	return &EventBus{subs: make(map[chan HarnessEvent]struct{})}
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
		b.subs = make(map[chan HarnessEvent]struct{})
	}
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if _, ok := b.subs[ch]; ok {
				delete(b.subs, ch)
				close(ch)
			}
			b.mu.Unlock()
		})
	}
	return ch, unsub
}

// Publish fans ev out without blocking; events for full subscriber buffers
// are dropped. Safe to call concurrently and after Close (no-op).
func (b *EventBus) Publish(ev HarnessEvent) {
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().Format(time.RFC3339Nano)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	for ch := range b.subs {
		select {
		case ch <- ev:
		default: // slow subscriber: drop rather than stall the harness
		}
	}
}

// Close closes every subscriber channel. Idempotent.
func (b *EventBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for ch := range b.subs {
		close(ch)
	}
	b.subs = make(map[chan HarnessEvent]struct{})
}
