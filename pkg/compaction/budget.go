package compaction

import (
	"sync"
	"unicode/utf8"

	"github.com/cloudwego/eino/schema"
)

// OutboundEstimator estimates outbound prompt tokens with CJK-aware heuristics
// and online per-model EMA calibration anchored to real provider PromptTokens
// (modeled on OpenMinis ContextPolicy.swift).
type OutboundEstimator struct {
	mu           sync.Mutex
	scaleByModel map[string]float64
}

// NewOutboundEstimator creates a thread-safe calibrated outbound token estimator.
func NewOutboundEstimator() *OutboundEstimator {
	return &OutboundEstimator{scaleByModel: make(map[string]float64)}
}

// EstimateRawTokens computes an uncalibrated CJK-aware token estimate across
// system/history/tool_calls/reasoning/tool outputs.
func EstimateRawTokens(messages []*schema.Message, systemPrompt string) int {
	total := estimateStringTokens(systemPrompt)
	for _, m := range messages {
		if m == nil {
			continue
		}
		// Per-message framing overhead (~4 tokens).
		total += 4
		total += estimateStringTokens(m.Content)
		total += estimateStringTokens(m.ReasoningContent)
		for _, tc := range m.ToolCalls {
			total += 6 + estimateStringTokens(tc.Function.Name) + estimateStringTokens(tc.Function.Arguments)
		}
		for _, part := range m.UserInputMultiContent {
			total += estimateStringTokens(part.Text)
			if part.Image != nil {
				// Conservative flat estimate for an image tile without counting base64 bytes.
				total += 768
			}
		}
	}
	return total
}

func estimateStringTokens(s string) int {
	if s == "" {
		return 0
	}
	asciiBytes := 0
	nonASCIIRunes := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			asciiBytes++
			i++
		} else {
			_, sz := utf8.DecodeRuneInString(s[i:])
			nonASCIIRunes++
			i += sz
		}
	}
	// ~4 ASCII chars/token, ~1.5 CJK/non-ASCII runes/token.
	toks := (asciiBytes + 3) / 4
	toks += (nonASCIIRunes*2 + 2) / 3
	return toks
}

// ScaleFactor returns the current calibration multiplier for modelKey (default 1.0).
func (e *OutboundEstimator) ScaleFactor(modelKey string) float64 {
	if e == nil {
		return 1.0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if f, ok := e.scaleByModel[modelKey]; ok && f > 0 {
		return f
	}
	return 1.0
}

// Estimate returns the calibrated outbound token estimate for modelKey.
func (e *OutboundEstimator) Estimate(modelKey string, messages []*schema.Message, systemPrompt string) int {
	raw := EstimateRawTokens(messages, systemPrompt)
	scale := e.ScaleFactor(modelKey)
	est := int(float64(raw)*scale + 0.5)
	if est < 0 {
		return 0
	}
	return est
}

// ObserveActual updates modelKey's calibration factor using EMA (0.7 old + 0.3 new)
// against real provider PromptTokens.
func (e *OutboundEstimator) ObserveActual(modelKey string, estimatedRawTokens, actualPromptTokens int) {
	if e == nil || estimatedRawTokens < 100 || actualPromptTokens <= 0 {
		return
	}
	ratio := float64(actualPromptTokens) / float64(estimatedRawTokens)
	if ratio < 0.5 {
		ratio = 0.5
	} else if ratio > 2.5 {
		ratio = 2.5
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.scaleByModel == nil {
		e.scaleByModel = make(map[string]float64)
	}
	prev, ok := e.scaleByModel[modelKey]
	if !ok || prev <= 0 {
		e.scaleByModel[modelKey] = ratio
		return
	}
	e.scaleByModel[modelKey] = 0.7*prev + 0.3*ratio
}

// CompactionGate implements a Usage-Anchored anti-empty-compaction hysteresis
// state machine (Alma pattern):
//   - Anchors context size to max(calibratedEstimate, lastRealPromptTokens).
//   - When a compaction yields insufficient savings (< 10% or < 1000 tokens),
//     pauses further compaction until context grows by min(50_000, 10% window)
//     instead of looping empty compactions on every subsequent step.
type CompactionGate struct {
	mu                  sync.Mutex
	lastPromptTokens    int
	pausedUntilTokens   int
	consecutiveLowYield int
}

// NewCompactionGate creates a new hysteresis gate.
func NewCompactionGate() *CompactionGate {
	return &CompactionGate{}
}

// RecordPromptUsage anchors the gate to the latest provider-reported PromptTokens.
func (g *CompactionGate) RecordPromptUsage(promptTokens int) {
	if g == nil || promptTokens <= 0 {
		return
	}
	g.mu.Lock()
	g.lastPromptTokens = promptTokens
	g.mu.Unlock()
}

// EffectiveTokens returns the usage-anchored token count.
func (g *CompactionGate) EffectiveTokens(estimatedTokens int) int {
	if g == nil {
		return estimatedTokens
	}
	g.mu.Lock()
	last := g.lastPromptTokens
	g.mu.Unlock()
	if last > estimatedTokens {
		return last
	}
	return estimatedTokens
}

// DefaultCompactionTokenCeiling caps default compaction thresholds for 1M-class
// context windows so sessions do not drift to 800K+.
const DefaultCompactionTokenCeiling = 690_000

// ShouldCompact evaluates whether compaction should trigger given estimatedTokens,
// contextWindow, and thresholdRatio (e.g. 0.75). For 1M-class windows, the
// threshold is capped at DefaultCompactionTokenCeiling (690,000 tokens).
func (g *CompactionGate) ShouldCompact(estimatedTokens, contextWindow int, thresholdRatio float64) (bool, string) {
	return g.ShouldCompactWithCeiling(estimatedTokens, contextWindow, thresholdRatio, 0)
}

// ShouldCompactWithCeiling evaluates compaction with an optional explicit token
// ceiling (maxThresholdTokens > 0) in addition to thresholdRatio and the 690K
// cap for 1M-class windows.
func (g *CompactionGate) ShouldCompactWithCeiling(estimatedTokens, contextWindow int, thresholdRatio float64, maxThresholdTokens int) (bool, string) {
	if contextWindow <= 0 || thresholdRatio <= 0 {
		return false, "disabled"
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	effective := estimatedTokens
	if g.lastPromptTokens > effective {
		effective = g.lastPromptTokens
	}
	limit := int(float64(contextWindow) * thresholdRatio)
	if maxThresholdTokens > 0 && (limit <= 0 || maxThresholdTokens < limit) {
		limit = maxThresholdTokens
	}
	if contextWindow >= 1_000_000 && limit > DefaultCompactionTokenCeiling {
		limit = DefaultCompactionTokenCeiling
	}
	if effective < limit {
		return false, "below_threshold"
	}
	if g.pausedUntilTokens > 0 && effective < g.pausedUntilTokens {
		return false, "hysteresis_paused"
	}
	return true, "threshold_exceeded"
}

// RecordCompactionOutcome updates hysteresis state based on realized token savings.
// If yield is insufficient, compaction pauses until context grows by
// min(50_000, max(4_000, contextWindow/10)).
func (g *CompactionGate) RecordCompactionOutcome(beforeTokens, afterTokens, contextWindow int) (lowYield bool) {
	if g == nil {
		return false
	}
	saved := beforeTokens - afterTokens
	minUseful := beforeTokens / 10
	if minUseful < 1000 {
		minUseful = 1000
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	// Reset usage anchor to post-compaction size so the next step does not
	// immediately re-trigger off stale pre-compaction PromptTokens.
	if afterTokens > 0 {
		g.lastPromptTokens = afterTokens
	} else {
		g.lastPromptTokens = 0
	}

	if saved < minUseful {
		g.consecutiveLowYield++
		growth := contextWindow / 10
		if growth < 4000 {
			growth = 4000
		}
		if growth > 50000 {
			growth = 50000
		}
		g.pausedUntilTokens = afterTokens + growth
		return true
	}
	g.consecutiveLowYield = 0
	g.pausedUntilTokens = 0
	return false
}

// State returns a snapshot of the gate's hysteresis counters for tests/telemetry.
func (g *CompactionGate) State() (lastPrompt, pausedUntil, lowYieldStreak int) {
	if g == nil {
		return 0, 0, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastPromptTokens, g.pausedUntilTokens, g.consecutiveLowYield
}
