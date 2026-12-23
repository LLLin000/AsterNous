package control

import (
	"fmt"
	"strings"
	"sync"
)

// SteeringQueue is a thread-safe FIFO for mid-turn user steering messages (§3.2.1).
// The zero value is ready to use.
type SteeringQueue struct {
	mu   sync.Mutex
	msgs []string
}

func NewSteeringQueue() *SteeringQueue { return &SteeringQueue{} }

func (q *SteeringQueue) Push(msg string) {
	q.mu.Lock()
	q.msgs = append(q.msgs, msg)
	q.mu.Unlock()
}

// Drain returns all pending messages in FIFO order and clears the queue.
func (q *SteeringQueue) Drain() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.msgs
	q.msgs = nil
	return out
}

func (q *SteeringQueue) HasPending() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.msgs) > 0
}

func (q *SteeringQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.msgs)
}

// PeekAll returns a snapshot copy of pending steering messages in FIFO order.
func (q *SteeringQueue) PeekAll() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.msgs) == 0 {
		return nil
	}
	out := make([]string, len(q.msgs))
	copy(out, q.msgs)
	return out
}

// Remove deletes and returns the steering message at idx (for UI dequeue/edit).
func (q *SteeringQueue) Remove(idx int) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if idx < 0 || idx >= len(q.msgs) {
		return "", false
	}
	msg := q.msgs[idx]
	q.msgs = append(q.msgs[:idx], q.msgs[idx+1:]...)
	return msg, true
}

// FollowUpQueue is a thread-safe FIFO for after-yield follow-up messages
// queued while a turn is streaming (runs cleanly after the active turn completes).
// The zero value is ready to use.
type FollowUpQueue struct {
	mu   sync.Mutex
	msgs []string
}

func NewFollowUpQueue() *FollowUpQueue { return &FollowUpQueue{} }

func (q *FollowUpQueue) Push(msg string) {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return
	}
	q.mu.Lock()
	q.msgs = append(q.msgs, msg)
	q.mu.Unlock()
}

// Pop removes and returns the oldest queued follow-up message.
func (q *FollowUpQueue) Pop() (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.msgs) == 0 {
		return "", false
	}
	msg := q.msgs[0]
	q.msgs = q.msgs[1:]
	if len(q.msgs) == 0 {
		q.msgs = nil
	}
	return msg, true
}

// PeekAll returns a snapshot copy of all queued follow-up messages in FIFO order.
func (q *FollowUpQueue) PeekAll() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.msgs) == 0 {
		return nil
	}
	out := make([]string, len(q.msgs))
	copy(out, q.msgs)
	return out
}

// Remove deletes and returns the queued follow-up message at idx (for UI dequeue/edit).
func (q *FollowUpQueue) Remove(idx int) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if idx < 0 || idx >= len(q.msgs) {
		return "", false
	}
	msg := q.msgs[idx]
	q.msgs = append(q.msgs[:idx], q.msgs[idx+1:]...)
	if len(q.msgs) == 0 {
		q.msgs = nil
	}
	return msg, true
}

// Drain returns all pending follow-up messages in FIFO order and clears the queue.
func (q *FollowUpQueue) Drain() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.msgs
	q.msgs = nil
	return out
}

func (q *FollowUpQueue) HasPending() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.msgs) > 0
}

func (q *FollowUpQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.msgs)
}

// DoomLoopGuard is a circuit breaker (§3.2.2): it trips when the same
// (toolName, normalizedArgs, errCode) fails threshold times consecutively.
type DoomLoopGuard struct {
	mu        sync.Mutex
	threshold int
	key       string
	count     int
}

func NewDoomLoopGuard(threshold int) *DoomLoopGuard {
	if threshold <= 0 {
		threshold = 3
	}
	return &DoomLoopGuard{threshold: threshold}
}

func (g *DoomLoopGuard) ensureThresholdLocked() int {
	if g.threshold <= 0 {
		g.threshold = 3
	}
	return g.threshold
}

// Record registers one tool call outcome. errCode == "" means success and
// resets the consecutive-failure streak. When tripped, hint is an actionable
// correction instruction (change approach / re-read state, do not retry as-is).
func (g *DoomLoopGuard) Record(toolName, argsJSON, errCode string) (tripped bool, hint string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if errCode == "" {
		g.key, g.count = "", 0
		return false, ""
	}
	key := toolName + "\x00" + normalizeArgs(argsJSON) + "\x00" + errCode
	if key == g.key {
		g.count++
	} else {
		g.key, g.count = key, 1
	}
	threshold := g.ensureThresholdLocked()
	if g.count >= threshold {
		return true, fmt.Sprintf(
			"doom loop: tool %q failed %d times in a row with identical args (error %q); stop retrying this call unchanged — re-read the current target state first, fix args (e.g. stale anchor/hash/unit), or change approach",
			toolName, g.count, errCode)
	}
	return false, ""
}

func (g *DoomLoopGuard) Reset() {
	g.mu.Lock()
	g.key, g.count = "", 0
	g.mu.Unlock()
}

// normalizeArgs removes all whitespace so semantically identical JSON with
// different spacing maps to one key. ponytail: whitespace-only normalization;
// key-ordering differences need real JSON canonicalization if they ever trip us.
func normalizeArgs(argsJSON string) string {
	return strings.Join(strings.Fields(argsJSON), "")
}

type BudgetConfig struct {
	MaxToolSteps     int     // per run; default 24
	MaxSessionTokens int     // per session; 0 = unlimited
	WarnRatio        float64 // warn at this fraction of a limit; default 0.8
}

type BudgetStats struct {
	ToolSteps     int
	SessionTokens int
}

// BudgetGuard tracks tool steps + session tokens against BudgetConfig (§3.2.4).
type BudgetGuard struct {
	mu    sync.Mutex
	cfg   BudgetConfig
	stats BudgetStats
}

func NewBudgetGuard(cfg BudgetConfig) *BudgetGuard {
	g := &BudgetGuard{cfg: cfg}
	g.applyDefaultsLocked()
	return g
}

func (g *BudgetGuard) applyDefaultsLocked() {
	if g.cfg.MaxToolSteps <= 0 {
		g.cfg.MaxToolSteps = 24
	}
	if g.cfg.WarnRatio <= 0 {
		g.cfg.WarnRatio = 0.8
	}
	if g.cfg.WarnRatio > 1 {
		g.cfg.WarnRatio = 1
	}
}

// RecordStep counts one tool step costing tokens. warn=true once either
// limit reaches WarnRatio (and has not been exceeded); exceeded=true at/over
// any limit — the caller should finish gracefully instead of starting new work.
func (g *BudgetGuard) RecordStep(tokens int) (warn bool, exceeded bool) {
	if tokens < 0 {
		tokens = 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.applyDefaultsLocked()
	g.stats.ToolSteps++
	g.stats.SessionTokens += tokens

	if g.stats.ToolSteps >= g.cfg.MaxToolSteps {
		exceeded = true
	}
	if g.cfg.MaxSessionTokens > 0 && g.stats.SessionTokens >= g.cfg.MaxSessionTokens {
		exceeded = true
	}
	if exceeded {
		return false, true
	}
	if float64(g.stats.ToolSteps) >= g.cfg.WarnRatio*float64(g.cfg.MaxToolSteps) {
		warn = true
	}
	if g.cfg.MaxSessionTokens > 0 &&
		float64(g.stats.SessionTokens) >= g.cfg.WarnRatio*float64(g.cfg.MaxSessionTokens) {
		warn = true
	}
	return warn, false
}

// RecordTokens records non-step LLM token consumption against MaxSessionTokens.
func (g *BudgetGuard) RecordTokens(tokens int) (warn bool, exceeded bool) {
	if tokens <= 0 {
		return false, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.applyDefaultsLocked()
	g.stats.SessionTokens += tokens
	if g.cfg.MaxSessionTokens > 0 && g.stats.SessionTokens >= g.cfg.MaxSessionTokens {
		return false, true
	}
	if g.cfg.MaxSessionTokens > 0 &&
		float64(g.stats.SessionTokens) >= g.cfg.WarnRatio*float64(g.cfg.MaxSessionTokens) {
		return true, false
	}
	return false, false
}

func (g *BudgetGuard) Stats() BudgetStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// ResetTurnSteps resets the per-turn tool step counter while preserving SessionTokens.
func (g *BudgetGuard) ResetTurnSteps() {
	g.mu.Lock()
	g.stats.ToolSteps = 0
	g.mu.Unlock()
}

func (g *BudgetGuard) Config() BudgetConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.applyDefaultsLocked()
	return g.cfg
}
