package control

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStreamWatchdogKeepaliveDoesNotResetAndPauseStopsClock(t *testing.T) {
	var fired atomic.Bool
	w := NewStreamWatchdog(WatchdogConfig{
		StreamSilence: 80 * time.Millisecond,
		ChattySilence: 60 * time.Millisecond,
		ToolSilence:   120 * time.Millisecond,
		TickInterval:  10 * time.Millisecond,
	}, func(string) {
		fired.Store(true)
	})
	defer w.Stop()

	// Pause while waiting for user approval: must NOT fire even after > 2x StreamSilence.
	w.Pause()
	time.Sleep(130 * time.Millisecond)
	if fired.Load() {
		t.Fatalf("watchdog fired while paused for user approval/ask_user")
	}
	w.Resume()

	// SSE keepalive (hasPayload=false) MUST NOT reset silence clock.
	for i := 0; i < 6; i++ {
		w.TouchActivity(false)
		time.Sleep(20 * time.Millisecond)
	}
	if !fired.Load() {
		t.Fatalf("expected watchdog to fire when only keepalive (hasPayload=false) frames arrived")
	}
	if tripped, reason := w.Tripped(); !tripped || !strings.Contains(reason, "silence") {
		t.Fatalf("expected Tripped()=true with reason, got (%v, %q)", tripped, reason)
	}
}

func TestWatchContextCancelsWithErrWatchdogTimeout(t *testing.T) {
	ctx, w, cleanup := WatchContext(context.Background(), WatchdogConfig{
		StreamSilence: 50 * time.Millisecond,
		TickInterval:  10 * time.Millisecond,
	})
	defer cleanup()

	select {
	case <-ctx.Done():
		if !errors.Is(context.Cause(ctx), ErrWatchdogTimeout) {
			t.Fatalf("expected ErrWatchdogTimeout cause, got %v", context.Cause(ctx))
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatalf("WatchContext did not cancel on silence (tripped=%v)", func() bool { b, _ := w.Tripped(); return b }())
	}
}

func TestRepeatCallGuardStripsVolatileTimestamps(t *testing.T) {
	g := NewRepeatCallGuard(3)
	out1 := `{"ok":true,"data":{"rows":4},"durationMs":12,"updatedAt":"2026-12-25T10:00:01Z"}`
	out2 := `{"ok":true,"data":{"rows":4},"durationMs":49,"updatedAt":"2026-12-25T10:00:05Z"}`
	out3 := `{"ok":true,"data":{"rows":4},"durationMs":91,"updatedAt":"2026-12-25T10:00:09Z"}`

	if tripped, _ := g.Record("read", `{"uri":"vault://a.asterml"}`, false, out1); tripped {
		t.Fatal("should not trip on 1st call")
	}
	if tripped, _ := g.Record("read", `{"uri": "vault://a.asterml"}`, false, out2); tripped {
		t.Fatal("should not trip on 2nd call")
	}
	tripped, hint := g.Record("read", `{"uri":"vault://a.asterml"}`, false, out3)
	if !tripped || !strings.Contains(hint, "repeatcall") {
		t.Fatalf("expected repeatcall trip on 3rd identical success call, got (%v, %q)", tripped, hint)
	}
}

func TestValidationErrorGuardTripsAfterThreeConsecutiveErrors(t *testing.T) {
	g := NewValidationErrorGuard(3)
	if tripped, _ := g.Record("edit", "[INVALID_ARGS] uri is required"); tripped {
		t.Fatal("should not trip on 1st validation error")
	}
	if tripped, _ := g.Record("edit", "malformed JSON arguments"); tripped {
		t.Fatal("should not trip on 2nd validation error")
	}
	tripped, hint := g.Record("edit", "missing required field expected_hash")
	if !tripped || !strings.Contains(hint, "repeated_validation_error") {
		t.Fatalf("expected repeated_validation_error trip on 3rd error, got (%v, %q)", tripped, hint)
	}
	// Success resets.
	if tripped, _ := g.Record("edit", ""); tripped {
		t.Fatal("success should reset guard")
	}
}

func TestRunawayArgsDetector(t *testing.T) {
	var d RunawayArgsDetector
	// Normal non-repeating JSON args should never trigger.
	normal := `{"uri":"asterml://current/raw","ops":[{"command_id":"doc.append","text":"Step 1 incubate 37C for 30 min, then wash 3x with PBS."}]}`
	if d.Feed(normal) {
		t.Fatal("false positive on normal tool args")
	}
	// Periodic repetition (period 19 bytes repeated 40 times = 760 bytes >= 512).
	chunk := `"well_A1":"sample",`
	tripped := false
	for i := 0; i < 40; i++ {
		if d.Feed(chunk) {
			tripped = true
			break
		}
	}
	if !tripped {
		t.Fatal("expected runaway detector to trip on periodic tool argument loop")
	}
}

func TestReasoningLoopDetector(t *testing.T) {
	var d ReasoningLoopDetector
	// Construct a 220-byte thought phrase repeated 5 times separated by ~1200 bytes (>4KB span).
	repeatedPhrase := strings.Repeat("Let me double-check the dilution factor for the 96-well plate layout again. ", 3) // ~228 bytes
	filler := func(n int) string {
		var b strings.Builder
		for i := 0; i < 20; i++ {
			b.WriteString("step ")
			b.WriteByte(byte('A' + (n+i)%26))
			b.WriteString(" intermediate note ")
			b.WriteByte(byte('0' + (n*3+i)%10))
			b.WriteString("; ")
		}
		return b.String()
	}

	tripped := false
	for i := 0; i < 6; i++ {
		if d.Feed(repeatedPhrase + filler(i) + filler(i+7)) {
			tripped = true
			break
		}
	}
	if !tripped {
		t.Fatal("expected ReasoningLoopDetector to trip on >=4 repeats spanning >=4KB")
	}
}
