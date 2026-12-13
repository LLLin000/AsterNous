package compaction

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/cloudwego/eino/schema"
)

// Invariant is a scientific or conversational fact that must survive compaction.
type Invariant struct {
	Kind   string
	Value  string
	Source string
}

type Config struct {
	MaxMessages int
	KeepRecent  int
	Summarizer  func(ctx context.Context, old []*schema.Message) (string, error)
}

type CompactionResult struct {
	Messages        []*schema.Message
	Anchored        []Invariant
	SummarizedCount int
	Report          FidelityReport
}

type FidelityReport struct {
	Passed  bool
	Total   int
	Missing []Invariant
}

type Compactor struct {
	config Config
}

func NewCompactor(config Config) *Compactor {
	if config.MaxMessages <= 0 {
		config.MaxMessages = 12
	}
	if config.KeepRecent < 0 {
		config.KeepRecent = 0
	}
	if config.KeepRecent == 0 {
		config.KeepRecent = 4
	}
	return &Compactor{config: config}
}

var (
	quantityRE = regexp.MustCompile(`(?i)(?:\d+(?:\.\d+)?\s*(?:mg\s*/\s*mL|ug\s*/\s*mL|µg\s*/\s*mL|ng\s*/\s*mL|uL|µL|mL|L|h|min|s|%|°C))`)
	countRE    = regexp.MustCompile(`(?i)(?:\b\d+\s*(?:samples?|replicates?|groups?)\b|\bn\s*=\s*\d+\b)`)
	timeRE     = regexp.MustCompile(`(?i)(?:\b(?:[01]?\d|2[0-3]):[0-5]\d\b|\bovernight\b)`)
)

// ExtractInvariants finds quantities, counts, and time constraints in message text,
// preserving pinned invariants first and deduplicating by kind and value.
func ExtractInvariants(messages []*schema.Message, pinned []Invariant) []Invariant {
	result := make([]Invariant, 0, len(pinned))
	seen := make(map[string]bool)
	add := func(inv Invariant) {
		key := strings.ToLower(inv.Kind) + "\x00" + strings.ToLower(strings.TrimSpace(inv.Value))
		if strings.TrimSpace(inv.Value) == "" || seen[key] {
			return
		}
		seen[key] = true
		result = append(result, inv)
	}
	for _, inv := range pinned {
		add(inv)
	}
	for _, message := range messages {
		if message == nil {
			continue
		}
		for _, match := range quantityRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "quantity", Value: match, Source: string(message.Role)})
		}
		for _, match := range countRE.FindAllString(message.Content, -1) {
			kind := "sample_count"
			add(Invariant{Kind: kind, Value: match, Source: string(message.Role)})
		}
		for _, match := range timeRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "time_constraint", Value: match, Source: string(message.Role)})
		}
	}
	return result
}

func VerifyFidelity(required []Invariant, compacted []*schema.Message) FidelityReport {
	var corpus strings.Builder
	for _, message := range compacted {
		if message != nil {
			corpus.WriteString(message.Content)
			corpus.WriteByte('\n')
		}
	}
	text := strings.ToLower(corpus.String())
	report := FidelityReport{Total: len(required)}
	for _, invariant := range required {
		if !strings.Contains(text, strings.ToLower(invariant.Value)) {
			report.Missing = append(report.Missing, invariant)
		}
	}
	report.Passed = len(report.Missing) == 0
	return report
}

func (c *Compactor) Compact(ctx context.Context, messages []*schema.Message, pinned []Invariant) (*CompactionResult, error) {
	anchored := ExtractInvariants(messages, pinned)
	if len(messages) <= c.config.MaxMessages {
		return &CompactionResult{Messages: messages, Anchored: anchored, Report: VerifyFidelity(anchored, messages)}, nil
	}
	keep := c.config.KeepRecent
	if keep > len(messages) {
		keep = len(messages)
	}
	old := messages[:len(messages)-keep]
	var summary string
	var err error
	if c.config.Summarizer != nil {
		summary, err = c.config.Summarizer(ctx, old)
		if err != nil {
			return nil, err
		}
	} else {
		summary = extractiveSummary(old)
	}
	result := make([]*schema.Message, 0, keep+2)
	if summary != "" {
		result = append(result, schema.SystemMessage(summary))
	}
	var anchor strings.Builder
	anchor.WriteString("[Scientific Invariants Anchor]\n")
	for _, invariant := range anchored {
		fmt.Fprintf(&anchor, "- %s: %s", invariant.Kind, invariant.Value)
		if invariant.Source != "" {
			fmt.Fprintf(&anchor, " (source: %s)", invariant.Source)
		}
		anchor.WriteByte('\n')
	}
	result = append(result, schema.SystemMessage(anchor.String()))
	result = append(result, messages[len(messages)-keep:]...)
	return &CompactionResult{
		Messages:        result,
		Anchored:        anchored,
		SummarizedCount: len(old),
		Report:          VerifyFidelity(anchored, result),
	}, nil
}

func extractiveSummary(messages []*schema.Message) string {
	var summary strings.Builder
	for _, message := range messages {
		if message != nil && message.Content != "" {
			if summary.Len() > 0 {
				summary.WriteByte('\n')
			}
			summary.WriteString(message.Content)
		}
	}
	return summary.String()
}

// ReduceToolResult spills oversized content and returns a bounded notice and excerpt.
func ReduceToolResult(toolName, content string, maxBytes int, spillFn func(string) (string, error)) (reduced string, spilled bool, err error) {
	if maxBytes < 0 || len(content) <= maxBytes {
		return content, false, nil
	}
	if spillFn == nil {
		return "", false, fmt.Errorf("spill function is required for oversized %s result", toolName)
	}
	handle, err := spillFn(content)
	if err != nil {
		return "", false, err
	}
	notice := fmt.Sprintf("[%s result spilled to %s; excerpt follows]\n", toolName, handle)
	if len(notice) >= maxBytes {
		return notice[:maxBytes], true, nil
	}
	remaining := maxBytes - len(notice)
	if remaining > len(content) {
		remaining = len(content)
	}
	return notice + content[:remaining], true, nil
}
