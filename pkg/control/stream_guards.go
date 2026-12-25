package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Sentinel errors returned by streaming runtime guards.
var (
	ErrWatchdogTimeout  = errors.New("stream watchdog silence timeout")
	ErrRunawayToolArgs  = errors.New("streaming tool arguments entered periodic runaway repetition")
	ErrReasoningLoop    = errors.New("thinking chain entered repetitive reasoning loop")
)

// WatchdogConfig configures the two-layer silent stream/tool watchdog.
type WatchdogConfig struct {
	// StreamSilence is the maximum silence before the first meaningful payload
	// delta arrives (thinking models often pause before first token). Default: 90s.
	StreamSilence time.Duration
	// ChattySilence is the maximum silence between meaningful payload deltas once
	// the model has started emitting text/reasoning/tool deltas. Default: 45s.
	ChattySilence time.Duration
	// ToolSilence is the maximum wall silence while executing a tool call. Default: 180s.
	ToolSilence time.Duration
	// TickInterval controls watchdog check cadence (default 500ms; override in tests).
	TickInterval time.Duration
}

// StreamWatchdog detects stalled SSE connections and silent tool hangs.
// Key invariants:
//   - Empty SSE keepalive frames MUST NOT call TouchActivity(true).
//   - Waiting for user approval or ask_user calls Pause()/Resume() so user
//     think time never triggers false-positive timeouts.
type StreamWatchdog struct {
	cfg WatchdogConfig

	mu           sync.Mutex
	lastActivity time.Time
	hasPayload   bool
	inTool       bool
	paused       bool
	tripped      bool
	tripReason   string
	stopCh       chan struct{}
	stopOnce     sync.Once
}

// NewStreamWatchdog starts a watchdog tied to parentCtx and invokes onTimeout
// if silence exceeds the active threshold while unpaused.
func NewStreamWatchdog(cfg WatchdogConfig, onTimeout func(reason string)) *StreamWatchdog {
	if cfg.StreamSilence <= 0 {
		cfg.StreamSilence = 90 * time.Second
	}
	if cfg.ChattySilence <= 0 {
		cfg.ChattySilence = 45 * time.Second
	}
	if cfg.ToolSilence <= 0 {
		cfg.ToolSilence = 180 * time.Second
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = 500 * time.Millisecond
	}
	w := &StreamWatchdog{
		cfg:          cfg,
		lastActivity: time.Now(),
		stopCh:       make(chan struct{}),
	}
	go w.loop(onTimeout)
	return w
}

func (w *StreamWatchdog) loop(onTimeout func(reason string)) {
	ticker := time.NewTicker(w.cfg.TickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stopCh:
			return
		case now := <-ticker.C:
			w.mu.Lock()
			if w.paused || w.tripped {
				w.mu.Unlock()
				continue
			}
			limit := w.cfg.StreamSilence
			stage := "stream_initial"
			if w.inTool {
				limit = w.cfg.ToolSilence
				stage = "tool_exec"
			} else if w.hasPayload {
				limit = w.cfg.ChattySilence
				stage = "stream_chatty"
			}
			if elapsed := now.Sub(w.lastActivity); elapsed >= limit {
				w.tripped = true
				w.tripReason = fmt.Sprintf("%s silence exceeded %s (elapsed %s)", stage, limit, elapsed.Round(time.Millisecond))
				reason := w.tripReason
				w.mu.Unlock()
				if onTimeout != nil {
					onTimeout(reason)
				}
				return
			}
			w.mu.Unlock()
		}
	}
}

// TouchActivity records meaningful payload progress. Passing hasPayload=false
// (e.g., an SSE keepalive/comment frame) intentionally DOES NOT reset the timer.
func (w *StreamWatchdog) TouchActivity(hasPayload bool) {
	if w == nil || !hasPayload {
		return
	}
	w.mu.Lock()
	w.lastActivity = time.Now()
	w.hasPayload = true
	w.mu.Unlock()
}

// ResetForNextStream resets the payload flag and activity clock before a new LLM call.
func (w *StreamWatchdog) ResetForNextStream() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.lastActivity = time.Now()
	w.hasPayload = false
	w.inTool = false
	w.mu.Unlock()
}

// EnterTool switches the active silence threshold to ToolSilence and resets the clock.
func (w *StreamWatchdog) EnterTool() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.inTool = true
	w.lastActivity = time.Now()
	w.mu.Unlock()
}

// ExitTool restores stream mode and resets the clock.
func (w *StreamWatchdog) ExitTool() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.inTool = false
	w.hasPayload = false
	w.lastActivity = time.Now()
	w.mu.Unlock()
}

// Pause suspends silence detection (e.g., while awaiting user approval or ask_user).
func (w *StreamWatchdog) Pause() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.paused = true
	w.mu.Unlock()
}

// Resume restarts silence detection with a fresh clock.
func (w *StreamWatchdog) Resume() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.paused = false
	w.lastActivity = time.Now()
	w.mu.Unlock()
}

// Tripped reports whether the watchdog fired and why.
func (w *StreamWatchdog) Tripped() (bool, string) {
	if w == nil {
		return false, ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tripped, w.tripReason
}

// Stop terminates the watchdog goroutine cleanly. Idempotent.
func (w *StreamWatchdog) Stop() {
	if w == nil {
		return
	}
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
}

// WatchContext returns a child context that is canceled if w trips.
func WatchContext(parent context.Context, cfg WatchdogConfig) (context.Context, *StreamWatchdog, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	w := NewStreamWatchdog(cfg, func(reason string) {
		cancel(fmt.Errorf("%w: %s", ErrWatchdogTimeout, reason))
	})
	cleanup := func() {
		w.Stop()
		cancel(nil)
	}
	return ctx, w, cleanup
}

// RepeatCallGuard trips when the model repeats the exact same successful (or
// identical-output) tool call `threshold` times in a row, stripping volatile
// timestamp/duration fields (*Ms / *At) before comparison.
type RepeatCallGuard struct {
	mu        sync.Mutex
	threshold int
	lastKey   string
	count     int
}

func NewRepeatCallGuard(threshold int) *RepeatCallGuard {
	if threshold <= 0 {
		threshold = 3
	}
	return &RepeatCallGuard{threshold: threshold}
}

// Record registers a completed tool call outcome. Returns (tripped, hint).
func (g *RepeatCallGuard) Record(toolName, argsJSON string, isErr bool, output string) (bool, string) {
	if g == nil {
		return false, ""
	}
	state := "ok"
	if isErr {
		state = "err"
	}
	normOut := stripVolatileFields(output)
	if len(normOut) > 1024 {
		normOut = normOut[:1024]
	}
	key := toolName + "\x00" + normalizeArgs(argsJSON) + "\x00" + state + "\x00" + normOut

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.threshold <= 0 {
		g.threshold = 3
	}
	if key == g.lastKey {
		g.count++
	} else {
		g.lastKey = key
		g.count = 1
	}
	if g.count >= g.threshold {
		return true, fmt.Sprintf(
			"repeatcall circuit breaker: tool %q returned identical %s output %d times in a row with the same arguments; stop repeating this call and proceed to the next step or answer the user directly",
			toolName, state, g.count,
		)
	}
	return false, ""
}

// Reset clears the repeat-call streak (e.g. on a new user turn).
func (g *RepeatCallGuard) Reset() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.lastKey = ""
	g.count = 0
	g.mu.Unlock()
}

// stripVolatileFields removes *Ms / *At / duration_ms / timestamp JSON keys so
// identical tool responses with differing wall clocks compare equal.
func stripVolatileFields(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return normalizeArgs(trimmed)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil || m == nil {
		return normalizeArgs(trimmed)
	}
	pruneVolatileMap(m)
	b, err := json.Marshal(m)
	if err != nil {
		return normalizeArgs(trimmed)
	}
	return string(b)
}

func pruneVolatileMap(m map[string]any) {
	for k, v := range m {
		kl := strings.ToLower(k)
		if strings.HasSuffix(k, "Ms") || strings.HasSuffix(k, "At") ||
			strings.HasSuffix(kl, "_ms") || strings.HasSuffix(kl, "_at") ||
			kl == "timestamp" || kl == "elapsed" || kl == "latency" {
			delete(m, k)
			continue
		}
		switch sub := v.(type) {
		case map[string]any:
			pruneVolatileMap(sub)
		case []any:
			for _, item := range sub {
				if sm, ok := item.(map[string]any); ok {
					pruneVolatileMap(sm)
				}
			}
		}
	}
}

// ValidationErrorGuard implements OpenMinis repeated_validation_error detection:
// trips when the same tool hits validation/argument errors `threshold` times
// consecutively (even if arguments vary slightly), preventing schema thrashing.
type ValidationErrorGuard struct {
	mu        sync.Mutex
	threshold int
	lastTool  string
	count     int
}

func NewValidationErrorGuard(threshold int) *ValidationErrorGuard {
	if threshold <= 0 {
		threshold = 3
	}
	return &ValidationErrorGuard{threshold: threshold}
}

// IsValidationError checks whether an error message represents a tool parameter
// or schema validation failure.
func IsValidationError(errMsg string) bool {
	if errMsg == "" {
		return false
	}
	l := strings.ToLower(errMsg)
	for _, needle := range []string{
		"invalid_args", "malformed json", "is required", "are required",
		"missing required", "unsupported", "unknown field", "schema",
		"validation", "cannot unmarshal",
	} {
		if strings.Contains(l, needle) {
			return true
		}
	}
	return false
}

// Record updates the validation-error streak for toolName. A non-validation error
// or success resets the streak.
func (g *ValidationErrorGuard) Record(toolName, errMsg string) (bool, string) {
	if g == nil {
		return false, ""
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.threshold <= 0 {
		g.threshold = 3
	}
	if !IsValidationError(errMsg) {
		g.lastTool = ""
		g.count = 0
		return false, ""
	}
	if g.lastTool == toolName {
		g.count++
	} else {
		g.lastTool = toolName
		g.count = 1
	}
	if g.count >= g.threshold {
		return true, fmt.Sprintf(
			"repeated_validation_error: tool %q failed argument validation %d times consecutively; stop guessing parameters, re-check the exact tool schema or ask the user for clarification",
			toolName, g.count,
		)
	}
	return false, ""
}

// Reset clears the streak.
func (g *ValidationErrorGuard) Reset() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.lastTool = ""
	g.count = 0
	g.mu.Unlock()
}

// RunawayArgsDetector detects periodic repetition (period <= 256 bytes) in the
// trailing 16 KB of streaming tool arguments so degenerate streams are cut
// immediately instead of burning output token budgets.
type RunawayArgsDetector struct {
	window []byte
}

const (
	runawayWindowBytes = 16384
	runawayMaxPeriod   = 256
)

// Feed appends a streaming argument delta and returns true if the tail exhibits
// sustained periodic repetition (period <= 256 bytes).
func (d *RunawayArgsDetector) Feed(delta string) bool {
	if delta == "" {
		return false
	}
	d.window = append(d.window, delta...)
	if len(d.window) > runawayWindowBytes {
		d.window = d.window[len(d.window)-runawayWindowBytes:]
	}
	return DetectPeriodicTail(d.window, runawayMaxPeriod)
}

// Reset clears buffered argument bytes.
func (d *RunawayArgsDetector) Reset() {
	d.window = d.window[:0]
}

// DetectPeriodicTail checks whether the tail of buf consists of a repeating
// byte pattern of period p (1 <= p <= maxPeriod) covering at least
// max(512, 8*p) bytes (minimum 8 full repetitions).
func DetectPeriodicTail(buf []byte, maxPeriod int) bool {
	n := len(buf)
	if n < 512 {
		return false
	}
	if maxPeriod <= 0 {
		maxPeriod = runawayMaxPeriod
	}
	for p := 1; p <= maxPeriod; p++ {
		minSpan := 8 * p
		if minSpan < 512 {
			minSpan = 512
		}
		if n < minSpan {
			continue
		}
		matched := true
		start := n - minSpan
		for i := start; i < n-p; i++ {
			if buf[i] != buf[i+p] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

// ReasoningLoopDetector halts degenerate thinking chains when any exact
// 200-byte chunk repeats >= 4 times within a 32 KB sliding window across a
// span of at least 4 KB.
type ReasoningLoopDetector struct {
	window []byte
}

const (
	reasoningWindowBytes = 32768
	reasoningBlockBytes  = 200
	reasoningMinRepeats  = 4
	reasoningMinSpan     = 4096
)

// Feed appends a thinking/reasoning delta and returns true when a reasoning
// loop is detected.
func (d *ReasoningLoopDetector) Feed(delta string) bool {
	if delta == "" {
		return false
	}
	d.window = append(d.window, delta...)
	if len(d.window) > reasoningWindowBytes {
		d.window = d.window[len(d.window)-reasoningWindowBytes:]
	}
	return DetectReasoningLoop(d.window)
}

// Reset clears buffered reasoning bytes.
func (d *ReasoningLoopDetector) Reset() {
	d.window = d.window[:0]
}

// DetectReasoningLoop returns true if any exact 200-byte slice repeats >= 4
// times within buf with (lastPos - firstPos) >= 4096 bytes.
// Uses an O(N) alignment-invariant Rabin-Karp rolling hash with exact-byte
// verification on hash match, catching repeated phrases at any byte offset.
func DetectReasoningLoop(buf []byte) bool {
	n := len(buf)
	if n < reasoningMinSpan+reasoningBlockBytes {
		return false
	}
	const base uint64 = 1315423911
	var pow uint64 = 1
	for i := 0; i < reasoningBlockBytes-1; i++ {
		pow *= base
	}
	var h uint64
	for i := 0; i < reasoningBlockBytes; i++ {
		h = h*base + uint64(buf[i])
	}

	type hit struct {
		first int
		last  int
		count int
	}
	seen := make(map[uint64]*hit, n/8)
	record := func(hash uint64, pos int) bool {
		if entry, ok := seen[hash]; ok {
			if pos >= entry.last+reasoningBlockBytes && string(buf[entry.first:entry.first+reasoningBlockBytes]) == string(buf[pos:pos+reasoningBlockBytes]) {
				entry.last = pos
				entry.count++
				if entry.count >= reasoningMinRepeats && (entry.last-entry.first) >= reasoningMinSpan {
					return true
				}
			}
			return false
		}
		seen[hash] = &hit{first: pos, last: pos, count: 1}
		return false
	}

	if record(h, 0) {
		return true
	}
	for pos := 1; pos+reasoningBlockBytes <= n; pos++ {
		h = (h-uint64(buf[pos-1])*pow)*base + uint64(buf[pos+reasoningBlockBytes-1])
		if record(h, pos) {
			return true
		}
	}
	return false
}
