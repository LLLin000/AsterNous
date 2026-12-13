package control

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func recvOneControlSpec(t *testing.T, ch <-chan HarnessEvent) HarnessEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("channel closed before event")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for event")
		return HarnessEvent{}
	}
}

func TestEventBusPubSubUnsubscribeCloseControlSpec(t *testing.T) {
	bus := NewEventBus()
	ch1, unsub1 := bus.Subscribe(8)
	ch2, _ := bus.Subscribe(8)

	bus.Publish(HarnessEvent{Kind: EventTextDelta, TurnID: "t1", Text: "hello"})
	for i, ch := range []<-chan HarnessEvent{ch1, ch2} {
		ev := recvOneControlSpec(t, ch)
		if ev.Kind != EventTextDelta || ev.Text != "hello" || ev.TurnID != "t1" || ev.Timestamp == "" {
			t.Fatalf("subscriber %d: unexpected event %+v", i, ev)
		}
	}

	// Unsubscribe: idempotent, channel closed, no further delivery.
	unsub1()
	unsub1()
	if _, ok := <-ch1; ok {
		// buffered channel may still drain; ch1 held exactly one already-read event, so it must be closed now
		t.Fatal("unsubscribed channel not closed")
	}
	bus.Publish(HarnessEvent{Kind: EventToolStarted, ToolName: "read"})
	if ev := recvOneControlSpec(t, ch2); ev.Kind != EventToolStarted {
		t.Fatalf("remaining subscriber: got %+v", ev)
	}

	// Slow subscriber (buffer full) must not block Publish; extra event dropped.
	slowBus := NewEventBus()
	slowCh, _ := slowBus.Subscribe(1)
	slowBus.Publish(HarnessEvent{Kind: EventTextDelta, Text: "first"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		slowBus.Publish(HarnessEvent{Kind: EventTextDelta, Text: "dropped"})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on slow subscriber")
	}
	if ev := recvOneControlSpec(t, slowCh); ev.Text != "first" {
		t.Fatalf("slow subscriber first event = %+v", ev)
	}
	select {
	case ev := <-slowCh:
		t.Fatalf("expected dropped event absent, got %+v", ev)
	default:
	}
	slowBus.Close()

	// Close: idempotent, closes channels, Publish/Subscribe after Close safe.
	bus.Close()
	bus.Close()
	bus.Publish(HarnessEvent{Kind: EventError, Error: "late"})
	if _, ok := <-ch2; ok {
		t.Fatal("channel not closed after Close drained")
	}
	lateCh, lateUnsub := bus.Subscribe(1)
	lateUnsub()
	if _, ok := <-lateCh; ok {
		t.Fatal("Subscribe after Close should return closed channel")
	}
}

func TestEventBusConcurrentPublishCloseControlSpec(t *testing.T) {
	bus := NewEventBus()
	_, unsub := bus.Subscribe(16)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				bus.Publish(HarnessEvent{Kind: EventThinkingDelta, Text: "x"})
			}
		}()
	}
	wg.Wait()
	bus.Close()
	unsub() // after Close: no-op, no panic / double close
	unsub()
}

func TestSteeringQueuePushDrainHasPendingControlSpec(t *testing.T) {
	var q SteeringQueue // zero value usable
	if q.HasPending() {
		t.Fatal("empty queue HasPending=true")
	}
	if got := q.Drain(); len(got) != 0 {
		t.Fatalf("empty Drain = %v", got)
	}
	q.Push("redirect: use SI units")
	q.Push("also re-read page 3")
	if !q.HasPending() {
		t.Fatal("HasPending=false after Push")
	}
	got := q.Drain()
	if len(got) != 2 || got[0] != "redirect: use SI units" || got[1] != "also re-read page 3" {
		t.Fatalf("Drain = %v", got)
	}
	if q.HasPending() {
		t.Fatal("HasPending=true after Drain")
	}
	// Concurrent producers.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); q.Push("m") }()
	}
	wg.Wait()
	if n := len(q.Drain()); n != 8 {
		t.Fatalf("concurrent Drain n=%d, want 8", n)
	}
}

func TestDoomLoopGuardTripsAndResetsControlSpec(t *testing.T) {
	g := NewDoomLoopGuard(0) // default 3
	args := `{"path":"a.dita","line":3}`
	if tripped, hint := g.Record("edit", args, "hash_mismatch"); tripped || hint != "" {
		t.Fatalf("1st failure tripped=%v hint=%q", tripped, hint)
	}
	// Whitespace-normalized args count as same call.
	if tripped, _ := g.Record("edit", `{ "path" : "a.dita" , "line" : 3 }`, "hash_mismatch"); tripped {
		t.Fatal("2nd failure tripped too early")
	}
	tripped, hint := g.Record("edit", args, "hash_mismatch")
	if !tripped {
		t.Fatal("3rd identical failure did not trip")
	}
	for _, want := range []string{"edit", "hash_mismatch", "re-read"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("hint %q missing %q", hint, want)
		}
	}
	// Still tripped on continued identical failure.
	if tripped, _ := g.Record("edit", args, "hash_mismatch"); !tripped {
		t.Fatal("4th identical failure should remain tripped")
	}
	// Different errCode breaks the streak.
	if tripped, _ := g.Record("edit", args, "other_error"); tripped {
		t.Fatal("different errCode should restart streak")
	}
	// Success resets.
	g.Record("edit", args, "hash_mismatch")
	g.Record("edit", args, "hash_mismatch")
	if tripped, hint := g.Record("edit", args, ""); tripped || hint != "" {
		t.Fatalf("success tripped=%v hint=%q", tripped, hint)
	}
	if tripped, _ := g.Record("edit", args, "hash_mismatch"); tripped {
		t.Fatal("tripped after only 1 post-reset failure")
	}
	// Explicit Reset.
	g.Reset()
	g.Record("edit", args, "hash_mismatch")
	if tripped, _ := g.Record("edit", args, "hash_mismatch"); tripped {
		t.Fatal("tripped after Reset + 2 failures")
	}
	if tripped, _ := g.Record("edit", args, "hash_mismatch"); !tripped {
		t.Fatal("did not trip at threshold after Reset + 3 failures")
	}
}

func TestBudgetGuardWarnAndExceededControlSpec(t *testing.T) {
	g := NewBudgetGuard(BudgetConfig{MaxToolSteps: 10, MaxSessionTokens: 1000, WarnRatio: 0.8})
	var warn, exceeded bool
	for i := 1; i < 8; i++ { // steps 1..7: below 80%
		warn, exceeded = g.RecordStep(100)
		if warn || exceeded {
			t.Fatalf("step %d: early warn=%v exceeded=%v", i, warn, exceeded)
		}
	}
	warn, exceeded = g.RecordStep(100) // step 8: 80% steps, 800/1000 tokens
	if !warn || exceeded {
		t.Fatalf("at WarnRatio: warn=%v exceeded=%v, want warn only", warn, exceeded)
	}
	warn, exceeded = g.RecordStep(100) // step 9
	if !warn || exceeded {
		t.Fatalf("step 9: warn=%v exceeded=%v", warn, exceeded)
	}
	warn, exceeded = g.RecordStep(100) // step 10 = MaxToolSteps
	if exceeded != true {
		t.Fatalf("at MaxToolSteps: warn=%v exceeded=%v", warn, exceeded)
	}
	if s := g.Stats(); s.ToolSteps != 10 || s.SessionTokens != 1000 {
		t.Fatalf("Stats=%+v", s)
	}

	// Token limit trips before step limit; defaults fill MaxToolSteps=24.
	g2 := NewBudgetGuard(BudgetConfig{MaxSessionTokens: 100})
	warn, exceeded = g2.RecordStep(80) // default WarnRatio 0.8
	if !warn || exceeded {
		t.Fatalf("token WarnRatio: warn=%v exceeded=%v", warn, exceeded)
	}
	warn, exceeded = g2.RecordStep(20) // 100 tokens
	if !exceeded {
		t.Fatalf("at MaxSessionTokens: warn=%v exceeded=%v", warn, exceeded)
	}
	if s := g2.Stats(); s.ToolSteps != 2 || s.SessionTokens != 100 {
		t.Fatalf("Stats=%+v", s)
	}
	// Default MaxToolSteps=24 on a fresh guard.
	g3 := NewBudgetGuard(BudgetConfig{})
	for i := 0; i < 23; i++ {
		g3.RecordStep(0)
	}
	if _, exceeded = g3.RecordStep(0); !exceeded {
		t.Fatal("default MaxToolSteps=24 not exceeded at step 24")
	}
}

func TestBudgetGuardResetTurnSteps(t *testing.T) {
	g := NewBudgetGuard(BudgetConfig{MaxToolSteps: 5, MaxSessionTokens: 1000})
	g.RecordStep(150)
	g.RecordStep(200)
	if s := g.Stats(); s.ToolSteps != 2 || s.SessionTokens != 350 {
		t.Fatalf("before reset: Stats=%+v", s)
	}
	g.ResetTurnSteps()
	if s := g.Stats(); s.ToolSteps != 0 || s.SessionTokens != 350 {
		t.Fatalf("after reset: Stats=%+v, want ToolSteps=0 SessionTokens=350", s)
	}
}
