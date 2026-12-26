package model

import "strings"

// DefaultCompactionTokenCeiling caps default compaction thresholds for 1M-class
// context windows so sessions compact before degrading into the 800K+ tail.
const DefaultCompactionTokenCeiling = 690_000

// ModelProfile selects per-model harness scaffolding (design §5): strong
// reasoning models get no step-by-step reminders; smaller/shorter-context
// models compact earlier.
type ModelProfile struct {
	Name                   string
	Dialect                Dialect
	ContextWindow          int
	ThinkingEffort         string // "off" | "low" | "medium" | "high"
	CompactThresholdRatio  float64
	CompactThresholdTokens int // optional explicit token cap; 0 derives from ratio & 690K ceiling
	InjectStepReminder     bool
}

// EffectiveCompactionThreshold returns the effective outbound token threshold
// for compaction, combining CompactThresholdRatio, optional CompactThresholdTokens,
// and the 690,000-token ceiling for 1M-class context windows.
func (p ModelProfile) EffectiveCompactionThreshold() int {
	if p.ContextWindow <= 0 {
		return 0
	}
	ratio := p.CompactThresholdRatio
	if ratio <= 0 {
		ratio = 0.65
	}
	limit := int(float64(p.ContextWindow) * ratio)
	if p.CompactThresholdTokens > 0 && (limit <= 0 || p.CompactThresholdTokens < limit) {
		limit = p.CompactThresholdTokens
	}
	if p.ContextWindow >= 1_000_000 && limit > DefaultCompactionTokenCeiling {
		limit = DefaultCompactionTokenCeiling
	}
	return limit
}

// DefaultProfile returns sensible defaults for a model name within a dialect.
// Unknown models get a conservative 128k window compacting at 0.65.
func DefaultProfile(dialect Dialect, modelName string) ModelProfile {
	name := modelName
	if name == "" {
		name = string(dialect)
	}
	m := strings.ToLower(modelName)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(m, s) {
				return true
			}
		}
		return false
	}

	small := has("-mini", "haiku", "flash", "lite", "small", "7b", "8b", "3b", "1b") // "-mini": avoid matching "gemini"
	strong := !small && has("opus", "sonnet", "gpt-5", "o3", "o4", "deepseek-r", "reasoning", "thinking")

	ctx := 128000
	switch {
	case has("1m", "1000000", "kimi", "gemini"):
		ctx = 1000000
	case has("200k"):
		ctx = 200000
	case has("gpt-5", "gpt-4.1", "o3", "o4"):
		ctx = 400000
	case has("claude"):
		ctx = 200000
	}

	ratio := 0.65
	switch {
	case small:
		ratio = 0.65
	case ctx >= 1000000:
		ratio = 0.69
	case ctx >= 200000:
		ratio = 0.75
	}

	threshTokens := int(float64(ctx) * ratio)
	if ctx >= 1_000_000 && threshTokens > DefaultCompactionTokenCeiling {
		threshTokens = DefaultCompactionTokenCeiling
	}

	effort := "medium"
	switch {
	case strong:
		effort = "high"
	case small:
		effort = "low"
	}

	return ModelProfile{
		Name:                   name,
		Dialect:                dialect,
		ContextWindow:          ctx,
		ThinkingEffort:         effort,
		CompactThresholdRatio:  ratio,
		CompactThresholdTokens: threshTokens,
		InjectStepReminder:     !strong,
	}
}
