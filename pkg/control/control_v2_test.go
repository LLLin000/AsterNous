package control

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestEventBusDualChannel_NoControlDropsUnderDeltaFlood(t *testing.T) {
	bus := NewEventBus()
	// Intentionally tiny buffer so streaming deltas overflow immediately.
	ch, unsub := bus.Subscribe(4)
	defer unsub()

	wantControls := []HarnessEvent{
		{Kind: EventTurnStarted, TurnID: "t1"},
		{Kind: EventToolStarted, TurnID: "t1", ToolName: "read", CallID: "c1"},
		{Kind: EventToolResult, TurnID: "t1", ToolName: "read", CallID: "c1"},
		{Kind: EventDraftWidgetUpdated, TurnID: "t1", DraftID: "d1"},
		{Kind: EventApprovalRequired, TurnID: "t1", InterruptID: "int-1"},
		{Kind: EventSubagentProgress, ParentTurnID: "t1", AgentID: "sub-1", Text: "done"},
		{Kind: EventError, TurnID: "t1", Error: "transient"},
		{Kind: EventTurnCompleted, TurnID: "t1"},
	}

	var wg sync.WaitGroup
	// Flood with 200 delta events concurrently alongside guaranteed control events.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			bus.Publish(HarnessEvent{Kind: EventTextDelta, TurnID: "t1", Text: fmt.Sprintf("d%d", i)})
			if i%2 == 0 {
				bus.Publish(HarnessEvent{Kind: EventThinkingDelta, TurnID: "t1", Text: "r"})
			}
		}
	}()
	for _, ev := range wantControls {
		bus.Publish(ev)
	}
	wg.Wait()
	bus.Close()

	var gotControls []EventKind
	deadline := time.After(3 * time.Second)
drainLoop:
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				break drainLoop
			}
			if ev.IsControlEvent() {
				gotControls = append(gotControls, ev.Kind)
			}
		case <-deadline:
			t.Fatal("timed out draining EventBus subscriber after Close")
		}
	}

	if len(gotControls) != len(wantControls) {
		t.Fatalf("expected all %d control events delivered without drop, got %d: %v", len(wantControls), len(gotControls), gotControls)
	}
	for i, want := range wantControls {
		if gotControls[i] != want.Kind {
			t.Fatalf("control event[%d] = %s, want %s (full=%v)", i, gotControls[i], want.Kind, gotControls)
		}
	}
}
