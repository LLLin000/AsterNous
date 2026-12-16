package compaction

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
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
	if config.Summarizer == nil {
		config.Summarizer = DefaultScientificSummarizer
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
	recent := messages[len(messages)-keep:]
	summarizer := c.config.Summarizer
	if summarizer == nil {
		summarizer = DefaultScientificSummarizer
	}
	summary, err := summarizer(ctx, old)
	if err != nil {
		return nil, err
	}

	preBytes := totalMessageBytes(messages)
	recentBytes := totalMessageBytes(recent)

	var anchor strings.Builder
	anchor.WriteString("[Scientific Invariants Anchor]\n")
	for _, invariant := range anchored {
		fmt.Fprintf(&anchor, "- %s: %s", invariant.Kind, invariant.Value)
		if invariant.Source != "" {
			fmt.Fprintf(&anchor, " (source: %s)", invariant.Source)
		}
		anchor.WriteByte('\n')
	}
	anchorStr := anchor.String()

	// Enforce post-compaction byte size strictly < pre-compaction byte size.
	if preBytes > 0 && len(summary)+len(anchorStr)+recentBytes >= preBytes {
		// Compact anchor first while keeping every invariant value verbatim for VerifyFidelity.
		vals := make([]string, 0, len(anchored))
		for _, inv := range anchored {
			vals = append(vals, inv.Value)
		}
		compactAnchor := "[Scientific Invariants Anchor] " + strings.Join(vals, "; ")
		if len(compactAnchor) < len(anchorStr) {
			anchorStr = compactAnchor
		}
		budget := preBytes - recentBytes - len(anchorStr) - 1
		if budget <= 0 {
			summary = ""
		} else if len(summary) > budget {
			if budget > 4 {
				summary = summary[:budget-3] + "..."
			} else {
				summary = ""
			}
		}
	}

	result := make([]*schema.Message, 0, keep+2)
	if summary != "" {
		result = append(result, schema.SystemMessage(summary))
	}
	result = append(result, schema.SystemMessage(anchorStr))
	result = append(result, recent...)
	return &CompactionResult{
		Messages:        result,
		Anchored:        anchored,
		SummarizedCount: len(old),
		Report:          VerifyFidelity(anchored, result),
	}, nil
}

func totalMessageBytes(msgs []*schema.Message) int {
	total := 0
	for _, m := range msgs {
		if m != nil {
			total += len(m.Content)
		}
	}
	return total
}

// DefaultScientificSummarizer deterministically condenses old conversation
// turns and verbose tool traces into a structured scientific state digest
// (active DraftIDs, ObjectRefs, DocHash, and key decisions/parameters).
func DefaultScientificSummarizer(_ context.Context, old []*schema.Message) (string, error) {
	drafts := map[string]string{}
	objRefs := map[string]bool{}
	var latestHash string
	var decisions []string
	seenDec := map[string]bool{}
	var toolOps []string
	seenOp := map[string]bool{}

	addRef := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" {
			objRefs[id] = true
		}
	}

	for _, msg := range old {
		if msg == nil {
			continue
		}
		txt := strings.TrimSpace(msg.Content)
		if txt == "" {
			continue
		}
		if strings.HasPrefix(txt, "{") {
			var env struct {
				Action      string   `json:"action"`
				Status      string   `json:"status"`
				DocHash     string   `json:"doc_hash"`
				NewHash     string   `json:"NewHash"`
				DraftID     string   `json:"draft_id"`
				Revision    int      `json:"revision"`
				ObjectRefs  []string `json:"object_refs"`
				AffectedIDs []string `json:"affected_ids"`
				DraftWidget *struct {
					DraftID   string `json:"draft_id"`
					Revision  int    `json:"revision"`
					Component string `json:"component"`
					Status    string `json:"status"`
				} `json:"draft_widget"`
				Delta *struct {
					AffectedIDs []string `json:"affected_ids"`
				} `json:"delta"`
			}
			if json.Unmarshal([]byte(txt), &env) == nil && (env.Action != "" || env.DraftID != "" || env.NewHash != "" || env.DocHash != "") {
				if env.DocHash != "" {
					latestHash = env.DocHash
				} else if env.NewHash != "" {
					latestHash = env.NewHash
				}
				for _, r := range env.ObjectRefs {
					addRef(r)
				}
				for _, r := range env.AffectedIDs {
					addRef(r)
				}
				if env.Delta != nil {
					for _, r := range env.Delta.AffectedIDs {
						addRef(r)
					}
				}
				did := env.DraftID
				rev := env.Revision
				comp := ""
				st := env.Status
				if env.DraftWidget != nil {
					if did == "" {
						did = env.DraftWidget.DraftID
					}
					if rev == 0 {
						rev = env.DraftWidget.Revision
					}
					comp = env.DraftWidget.Component
					if env.DraftWidget.Status != "" {
						st = env.DraftWidget.Status
					}
				}
				if did != "" {
					desc := st
					if comp != "" {
						desc = comp + ":" + st
					}
					if rev > 0 {
						desc = fmt.Sprintf("%s (rev %d)", desc, rev)
					}
					drafts[did] = desc
				}
				if env.Action != "" {
					opLine := fmt.Sprintf("%s=%s", env.Action, env.Status)
					if !seenOp[opLine] {
						seenOp[opLine] = true
						toolOps = append(toolOps, opLine)
					}
				}
				continue
			}
		}

		// Condense prose turns (skipping injected reminders/anchors).
		line := strings.Split(txt, "\n")[0]
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "[Scientific Invariants Anchor]") {
			continue
		}
		if len(line) > 120 {
			line = line[:117] + "..."
		}
		key := string(msg.Role) + ":" + line
		if !seenDec[key] && len(decisions) < 6 {
			seenDec[key] = true
			decisions = append(decisions, fmt.Sprintf("[%s] %s", msg.Role, line))
		}
	}

	var b strings.Builder
	b.WriteString("[Compacted Scientific State Digest]\n")
	if latestHash != "" {
		short := latestHash
		if len(short) > 12 {
			short = short[:12]
		}
		fmt.Fprintf(&b, "DocHash: %s\n", short)
	}
	if len(drafts) > 0 {
		ids := make([]string, 0, len(drafts))
		for id := range drafts {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, fmt.Sprintf("%s(%s)", id, drafts[id]))
		}
		fmt.Fprintf(&b, "DraftIDs: %s\n", strings.Join(parts, ", "))
	}
	if len(objRefs) > 0 {
		refs := make([]string, 0, len(objRefs))
		for id := range objRefs {
			refs = append(refs, id)
		}
		sort.Strings(refs)
		fmt.Fprintf(&b, "ObjectRefs: %s\n", strings.Join(refs, ", "))
	}
	if len(toolOps) > 0 {
		fmt.Fprintf(&b, "PriorActions: %s\n", strings.Join(toolOps, "; "))
	}
	if len(decisions) > 0 {
		b.WriteString("KeyContext:\n")
		for _, d := range decisions {
			fmt.Fprintf(&b, "- %s\n", d)
		}
	}
	return strings.TrimSpace(b.String()), nil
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
