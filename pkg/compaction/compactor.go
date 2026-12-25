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
	quantityRE = regexp.MustCompile(`(?i)(?:\d+(?:\.\d+)?\s*(?:mg\s*/\s*mL|ug\s*/\s*mL|µg\s*/\s*mL|ng\s*/\s*mL|mmol\s*/\s*L|mM|uM|µM|nM|uL|µL|mL|L|h|min|s|%|°C))`)
	countRE    = regexp.MustCompile(`(?i)(?:\b\d+\s*(?:samples?|replicates?|groups?)\b|\bn\s*=\s*\d+\b)`)
	timeRE     = regexp.MustCompile(`(?i)(?:\b(?:[01]?\d|2[0-3]):[0-5]\d\b|\bovernight\b)`)
	doiRE      = regexp.MustCompile(`(?i)\b10\.\d{4,9}/[-._;()/:A-Za-z0-9]+`)
	pmidRE     = regexp.MustCompile(`(?i)\bPMID[:\s]*\d{6,9}\b`)
	catNoRE    = regexp.MustCompile(`(?i)\b(?:Cat\.?\s*#?|Catalog\s*#?|货号[:：]?)\s*[A-Za-z0-9][A-Za-z0-9._-]{2,24}`)
	blockIDRE  = regexp.MustCompile(`\b(?:blk|plate|calc|step|grp|draft)_[A-Za-z0-9_-]{2,40}\b|\b(?:blk|draft)-[A-Za-z0-9_-]{2,40}\b`)
)

// ExtractInvariants finds scientific identifiers (DOI, PMID, Cat#, BlockIDs),
// quantities/concentrations, counts, and time constraints in message text,
// preserving pinned invariants first and deduplicating by kind and value.
func ExtractInvariants(messages []*schema.Message, pinned []Invariant) []Invariant {
	result := make([]Invariant, 0, len(pinned))
	seen := make(map[string]bool)
	add := func(inv Invariant) {
		val := strings.TrimRight(strings.TrimSpace(inv.Value), ".,;)")
		key := strings.ToLower(inv.Kind) + "\x00" + strings.ToLower(val)
		if val == "" || seen[key] {
			return
		}
		seen[key] = true
		inv.Value = val
		result = append(result, inv)
	}
	for _, inv := range pinned {
		add(inv)
	}
	for _, message := range messages {
		if message == nil {
			continue
		}
		src := string(message.Role)
		for _, match := range doiRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "doi", Value: match, Source: src})
		}
		for _, match := range pmidRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "pmid", Value: match, Source: src})
		}
		for _, match := range catNoRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "catalog_no", Value: match, Source: src})
		}
		for _, match := range blockIDRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "block_id", Value: match, Source: src})
		}
		for _, match := range quantityRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "quantity", Value: match, Source: src})
		}
		for _, match := range countRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "sample_count", Value: match, Source: src})
		}
		for _, match := range timeRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "time_constraint", Value: match, Source: src})
		}
	}
	return result
}

// VerifyIdentifierFidelity performs verbatim verification strictly on scientific
// identifiers (DOI, PMID, Cat#, quantities/concentrations, sample counts, BlockIDs)
// rather than arbitrary free-form prose, avoiding false-positive compaction retries.
func VerifyIdentifierFidelity(required []Invariant, compacted []*schema.Message) FidelityReport {
	filtered := make([]Invariant, 0, len(required))
	for _, inv := range required {
		switch strings.ToLower(inv.Kind) {
		case "doi", "pmid", "catalog_no", "block_id", "quantity", "sample_count", "time_constraint":
			filtered = append(filtered, inv)
		}
	}
	return VerifyFidelity(filtered, compacted)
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

	anchorStr := FormatScientificAnchor(anchored)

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
	b.WriteString("## Active work\n")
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
	b.WriteString("## Constraints\n")
	if len(toolOps) > 0 {
		fmt.Fprintf(&b, "PriorActions: %s\n", strings.Join(toolOps, "; "))
	}
	b.WriteString("## Decisions\n")
	b.WriteString("## Context\n")
	if len(decisions) > 0 {
		b.WriteString("KeyContext:\n")
		for _, d := range decisions {
			fmt.Fprintf(&b, "- %s\n", d)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// CompactForce runs compaction whenever len(messages) > KeepRecent (used when
// outbound token threshold triggers even if message count <= MaxMessages).
func (c *Compactor) CompactForce(ctx context.Context, messages []*schema.Message, pinned []Invariant) (*CompactionResult, error) {
	keep := c.config.KeepRecent
	if keep <= 0 {
		keep = 4
	}
	if len(messages) <= keep {
		anchored := ExtractInvariants(messages, pinned)
		return &CompactionResult{
			Messages: messages,
			Anchored: anchored,
			Report:   VerifyIdentifierFidelity(anchored, messages),
		}, nil
	}
	forced := *c
	forced.config.MaxMessages = keep
	return forced.Compact(ctx, messages, pinned)
}

// FormatScientificAnchor renders pinned & extracted invariants with explicit
// "## Constraints" and "✗ 勿重试" rejected-option markers.
func FormatScientificAnchor(anchored []Invariant) string {
	var b strings.Builder
	b.WriteString("[Scientific Invariants Anchor]\n")
	for _, inv := range anchored {
		if strings.EqualFold(inv.Kind, "rejected_option") {
			fmt.Fprintf(&b, "- ✗ 勿重试 (%s): %s", inv.Kind, inv.Value)
		} else {
			fmt.Fprintf(&b, "- %s: %s", inv.Kind, inv.Value)
		}
		if inv.Source != "" {
			fmt.Fprintf(&b, " (source: %s)", inv.Source)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// BuildScientificHandoffPrompt builds the 4-section scientific handoff prompt
// for LLM-assisted compaction (Active work -> Constraints -> Decisions with ✗ -> Context).
func BuildScientificHandoffPrompt(old []*schema.Message, pinned []Invariant) string {
	var b strings.Builder
	b.WriteString("Summarize the compacted scientific session into EXACTLY 4 concise markdown sections in this order:\n")
	b.WriteString("1. ## Active work (current experiment goal, active document URI/hash, open block/draft IDs, immediate next action)\n")
	b.WriteString("2. ## Constraints (user constraints, sample counts, concentrations/units, ModeLab/safety rules)\n")
	b.WriteString("3. ## Decisions (confirmed choices AND rejected approaches explicitly prefixed with '✗ 勿重试')\n")
	b.WriteString("4. ## Context (key literature/reagent identifiers: DOI, PMID, Cat#, BlockIDs — preserve verbatim)\n")
	if len(pinned) > 0 {
		b.WriteString("\nPinned invariants to preserve verbatim:\n")
		for _, inv := range pinned {
			if strings.EqualFold(inv.Kind, "rejected_option") {
				fmt.Fprintf(&b, "- ✗ 勿重试: %s\n", inv.Value)
			} else {
				fmt.Fprintf(&b, "- [%s] %s\n", inv.Kind, inv.Value)
			}
		}
	}
	fmt.Fprintf(&b, "\nMessages to compact: %d\n", len(old))
	return b.String()
}

// PostCompactionReminder returns the implicit <system-reminder> injected once on
// the first model generation immediately after compaction.
func PostCompactionReminder(res *CompactionResult) string {
	if res == nil || res.SummarizedCount <= 0 {
		return ""
	}
	return fmt.Sprintf(
		"<system-reminder>Conversation history was compacted (%d earlier messages summarized; %d scientific invariants anchored). Continue directly from \"## Active work\", preserve all verbatim identifiers (DOI/PMID/Cat#/units/BlockIDs), and strictly obey every \"✗ 勿重试\" decision without re-asking the user.</system-reminder>",
		res.SummarizedCount, len(res.Anchored),
	)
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
