package compaction

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// HandoffGenerator is the minimal LLM generation interface for Tier-1
// LLM-assisted scientific handoff compaction. Any eino chat model satisfies it.
type HandoffGenerator interface {
	Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error)
}

const defaultHandoffTimeout = 15 * time.Second

// Invariant is a scientific or conversational fact that must survive compaction.
type Invariant struct {
	Kind   string
	Value  string
	Source string
}

// ConfirmedDecision represents a deterministic user-confirmed lab parameter or
// choice (e.g. from ask_user) that MUST survive every /compact verbatim.
type ConfirmedDecision struct {
	Question  string `json:"question"`
	Answer    string `json:"answer"`
	Timestamp string `json:"timestamp,omitempty"`
}

type Config struct {
	MaxMessages int
	KeepRecent  int
	Summarizer  func(ctx context.Context, old []*schema.Message) (string, error)
	// HandoffModel optionally enables Tier-1 LLM scientific handoff compaction
	// via BuildCompactionPrompt + VerifyIdentifierFidelity verification,
	// falling back to Summarizer (DefaultScientificSummarizer) on error/timeout
	// or identifier fidelity failure. When nil, deterministic compaction runs directly.
	HandoffModel   HandoffGenerator
	HandoffTimeout time.Duration
	// Focus optionally steers manual compaction (/compact <focus>) to retain
	// extra detail around a user-specified topic or experimental step.
	Focus string
	// ConfirmedDecisions carries persisted user-confirmed ask_user Q&A pairs
	// that are injected verbatim ahead of the transcript and deterministically
	// backfilled via EnsureConfirmedDecisions if omitted by the summarizer.
	ConfirmedDecisions []ConfirmedDecision
}

type CompactionResult struct {
	Messages        []*schema.Message
	Anchored        []Invariant
	SummarizedCount int
	Report          FidelityReport
	TierUsed        string // "none" | "handoff_llm" | "deterministic" | "deterministic_fallback"
	FallbackReason  string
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
	if config.HandoffTimeout <= 0 {
		config.HandoffTimeout = defaultHandoffTimeout
	}
	return &Compactor{config: config}
}

var (
	quantityRE = regexp.MustCompile(`(?i)(?:\d+(?:\.\d+)?\s*(?:mg\s*/\s*mL|ug\s*/\s*mL|µg\s*/\s*mL|ng\s*/\s*mL|mmol\s*/\s*L|mM|uM|µM|nM|uL|µL|mL|L|h|min|s|%|°C))`)
	countRE    = regexp.MustCompile(`(?i)(?:\b\d+\s*(?:samples?|replicates?|groups?)\b|\bn\s*=\s*\d+\b)`)
	timeRE     = regexp.MustCompile(`(?i)(?:\b(?:[01]?\d|2[0-3]):[0-5]\d\b|\bovernight\b)`)
	doiRE      = regexp.MustCompile(`(?i)\b10\.\d{4,9}/[-._;()/:A-Za-z0-9]+`)
	pmidRE     = regexp.MustCompile(`(?i)\bPMID[:\s]*\d{6,9}\b`)
	rridRE     = regexp.MustCompile(`(?i)\bRRID:\s*[A-Za-z]+_[A-Za-z0-9-]+\b`)
	cageCodeRE = regexp.MustCompile(`\b(?:vivarium://cage/|cage[\s#:]+)?([CMRV]-\d{3,4})\b`)
	catNoRE    = regexp.MustCompile(`(?i)(?:\b(?:Catalog\s*(?:No\.?|#|:)?|Cat(?:\.\s*(?:No\.?|#)?|\s*#))|货号[:：]?)\s*[A-Za-z0-9][A-Za-z0-9._-]{2,24}`)
	blockIDRE  = regexp.MustCompile(`\b(?:blk|plate|calc|step|grp|draft)_[A-Za-z0-9_-]{2,40}\b|\b(?:blk|draft)-[A-Za-z0-9_-]{2,40}\b`)
)

// ExtractInvariants finds scientific identifiers (DOI, PMID, RRID, CageCode, Cat#, BlockIDs),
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
		for _, match := range rridRE.FindAllString(message.Content, -1) {
			add(Invariant{Kind: "rrid", Value: match, Source: src})
		}
		for _, sub := range cageCodeRE.FindAllStringSubmatch(message.Content, -1) {
			if len(sub) > 1 {
				add(Invariant{Kind: "cage_code", Value: sub[1], Source: src})
			}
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
// identifiers (DOI, PMID, RRID, CageCode, Cat#, quantities/concentrations, sample counts, BlockIDs)
// rather than arbitrary free-form prose, avoiding false-positive compaction retries.
func VerifyIdentifierFidelity(required []Invariant, compacted []*schema.Message) FidelityReport {
	filtered := make([]Invariant, 0, len(required))
	for _, inv := range required {
		switch strings.ToLower(inv.Kind) {
		case "doi", "pmid", "rrid", "cage_code", "catalog_no", "block_id", "quantity", "sample_count", "time_constraint":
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

func collectConfirmedDecisions(cfgDecisions []ConfirmedDecision, pinned []Invariant) []ConfirmedDecision {
	out := make([]ConfirmedDecision, 0, len(cfgDecisions))
	for _, d := range cfgDecisions {
		q := strings.TrimSpace(d.Question)
		a := strings.TrimSpace(d.Answer)
		if q == "" && a == "" {
			continue
		}
		out = append(out, ConfirmedDecision{
			Question:  q,
			Answer:    a,
			Timestamp: strings.TrimSpace(d.Timestamp),
		})
	}
	for _, inv := range pinned {
		if !strings.EqualFold(strings.TrimSpace(inv.Kind), "confirmed_decision") {
			continue
		}
		val := strings.TrimSpace(inv.Value)
		if val == "" {
			continue
		}
		q, a := splitDecisionPair(val)
		out = append(out, ConfirmedDecision{Question: q, Answer: a})
	}
	return deduplicateConfirmedDecisions(out)
}

func splitDecisionPair(s string) (string, string) {
	for _, sep := range []string{" -> ", " → ", " => "} {
		if idx := strings.Index(s, sep); idx >= 0 {
			return strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+len(sep):])
		}
	}
	return "", strings.TrimSpace(s)
}

func deduplicateConfirmedDecisions(in []ConfirmedDecision) []ConfirmedDecision {
	if len(in) == 0 {
		return nil
	}
	type indexed struct {
		dec ConfirmedDecision
		key string
	}
	var list []indexed
	posByKey := make(map[string]int, len(in))
	for _, d := range in {
		q := strings.TrimSpace(d.Question)
		a := strings.TrimSpace(d.Answer)
		if q == "" && a == "" {
			continue
		}
		norm := ConfirmedDecision{Question: q, Answer: a, Timestamp: strings.TrimSpace(d.Timestamp)}
		var key string
		if q != "" {
			key = "q:" + strings.ToLower(q)
		} else {
			key = "a:" + strings.ToLower(a)
		}
		if idx, exists := posByKey[key]; exists {
			// Latest confirmed answer for the same question wins.
			list[idx].dec = norm
			continue
		}
		posByKey[key] = len(list)
		list = append(list, indexed{dec: norm, key: key})
	}
	out := make([]ConfirmedDecision, len(list))
	for i, it := range list {
		out[i] = it.dec
	}
	return out
}

func formatConfirmedDecisionLine(d ConfirmedDecision) string {
	q := strings.TrimSpace(d.Question)
	a := strings.TrimSpace(d.Answer)
	switch {
	case q != "" && a != "":
		return fmt.Sprintf("- %s -> %s", q, a)
	case a != "":
		return "- " + a
	case q != "":
		return "- " + q
	default:
		return ""
	}
}

// FormatConfirmedDecisionsBlock renders persisted user decisions as an explicit
// verbatim <confirmed-decisions> XML block prepended ahead of compaction transcripts.
func FormatConfirmedDecisionsBlock(decisions []ConfirmedDecision) string {
	dedup := deduplicateConfirmedDecisions(decisions)
	if len(dedup) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<confirmed-decisions>\n")
	for _, d := range dedup {
		if line := formatConfirmedDecisionLine(d); line != "" {
			b.WriteString(line)
			if d.Timestamp != "" {
				b.WriteString(" (" + d.Timestamp + ")")
			}
			b.WriteByte('\n')
		}
	}
	b.WriteString("</confirmed-decisions>")
	return b.String()
}

// EnsureConfirmedDecisions performs idempotent post-compaction Go reconciliation:
// it verifies every confirmed user decision is present verbatim in summary and
// backfills any omitted item under "## Confirmed Decisions (User)".
func EnsureConfirmedDecisions(summary string, decisions []ConfirmedDecision) string {
	dedup := deduplicateConfirmedDecisions(decisions)
	if len(dedup) == 0 {
		return summary
	}
	lowerSummary := strings.ToLower(summary)
	var missingLines []string
	for _, d := range dedup {
		q := strings.ToLower(strings.TrimSpace(d.Question))
		a := strings.ToLower(strings.TrimSpace(d.Answer))
		present := false
		if q != "" && a != "" {
			present = strings.Contains(lowerSummary, q) && strings.Contains(lowerSummary, a)
		} else if a != "" {
			present = strings.Contains(lowerSummary, a)
		} else if q != "" {
			present = strings.Contains(lowerSummary, q)
		}
		if !present {
			if line := formatConfirmedDecisionLine(d); line != "" {
				missingLines = append(missingLines, line)
			}
		}
	}
	if len(missingLines) == 0 {
		return summary
	}
	trimmed := strings.TrimSpace(summary)
	block := strings.Join(missingLines, "\n")
	if trimmed == "" {
		return "## Confirmed Decisions (User)\n" + block
	}

	// If "## Confirmed Decisions (User)" heading already exists, insert missing
	// lines at the end of that section (before the next "## " heading).
	lines := strings.Split(trimmed, "\n")
	secStart := -1
	for i, ln := range lines {
		if strings.EqualFold(strings.TrimSpace(ln), "## Confirmed Decisions (User)") {
			secStart = i
			break
		}
	}
	if secStart >= 0 {
		insertAt := len(lines)
		for i := secStart + 1; i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") {
				insertAt = i
				break
			}
		}
		var next []string
		next = append(next, lines[:insertAt]...)
		next = append(next, missingLines...)
		next = append(next, lines[insertAt:]...)
		return strings.Join(next, "\n")
	}

	// Otherwise insert right after "## Active Work" / "## Active work" section if present.
	activeStart := -1
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.EqualFold(t, "## Active Work") {
			activeStart = i
			break
		}
	}
	if activeStart >= 0 {
		insertAt := len(lines)
		for i := activeStart + 1; i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "## ") {
				insertAt = i
				break
			}
		}
		var next []string
		next = append(next, lines[:insertAt]...)
		next = append(next, "## Confirmed Decisions (User)")
		next = append(next, missingLines...)
		next = append(next, lines[insertAt:]...)
		return strings.Join(next, "\n")
	}

	return trimmed + "\n\n## Confirmed Decisions (User)\n" + block
}

func (c *Compactor) Compact(ctx context.Context, messages []*schema.Message, pinned []Invariant) (*CompactionResult, error) {
	allDecisions := collectConfirmedDecisions(c.config.ConfirmedDecisions, pinned)
	mergedPinned := append([]Invariant(nil), pinned...)
	for _, d := range allDecisions {
		val := strings.TrimPrefix(formatConfirmedDecisionLine(d), "- ")
		if val != "" {
			mergedPinned = append(mergedPinned, Invariant{
				Kind:   "confirmed_decision",
				Value:  val,
				Source: "user",
			})
		}
	}
	anchored := ExtractInvariants(messages, mergedPinned)
	if len(messages) <= c.config.MaxMessages {
		return &CompactionResult{
			Messages: messages,
			Anchored: anchored,
			Report:   VerifyFidelity(anchored, messages),
			TierUsed: "none",
		}, nil
	}
	keep := c.config.KeepRecent
	if keep > len(messages) {
		keep = len(messages)
	}
	split := alignCompactionSplit(messages, len(messages)-keep)
	if split == 0 {
		return &CompactionResult{
			Messages: messages,
			Anchored: anchored,
			Report:   VerifyFidelity(anchored, messages),
			TierUsed: "none",
		}, nil
	}
	old := messages[:split]
	recent := messages[split:]

	summary, tierUsed, fallbackReason, err := c.runCompactionCascade(ctx, old, recent, anchored, allDecisions)
	if err != nil {
		return nil, err
	}
	summary = EnsureConfirmedDecisions(summary, allDecisions)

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
				summary = truncateUTF8Prefix(summary, budget-3) + "..."
			} else {
				summary = ""
			}
		}
	}
	// If summary is non-empty, ensure confirmed decisions were not truncated away.
	if len(allDecisions) > 0 && summary != "" {
		summary = EnsureConfirmedDecisions(summary, allDecisions)
	}

	result := make([]*schema.Message, 0, len(recent)+2)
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
		TierUsed:        tierUsed,
		FallbackReason:  fallbackReason,
	}, nil
}

// alignCompactionSplit aligns a candidate compaction boundary strictly to a safe
// assistant(ToolCalls) <-> tool(ToolCallID) group boundary:
//   - If messages[split] is a Tool output (skipping any nil slots), walk backward
//     past consecutive Tool (or nil) entries to locate the owning Assistant message
//     with len(ToolCalls) > 0; if that index > 0, move split there so the entire
//     tool group remains intact in recent.
//   - If walking back would leave old empty (back == 0) or no owning assistant
//     exists, walk split forward past all leading Tool (or nil) messages so recent
//     NEVER begins with an orphaned tool output.
func alignCompactionSplit(messages []*schema.Message, split int) int {
	if split < 0 {
		split = 0
	}
	if split >= len(messages) {
		return len(messages)
	}
	probe := split
	for probe < len(messages) && messages[probe] == nil {
		probe++
	}
	if probe >= len(messages) {
		return len(messages)
	}
	if messages[probe].Role != schema.Tool {
		return probe
	}
	back := probe - 1
	for back >= 0 && (messages[back] == nil || messages[back].Role == schema.Tool) {
		back--
	}
	if back > 0 && messages[back] != nil && messages[back].Role == schema.Assistant && len(messages[back].ToolCalls) > 0 {
		return back
	}
	fwd := probe
	for fwd < len(messages) && (messages[fwd] == nil || messages[fwd].Role == schema.Tool) {
		fwd++
	}
	return fwd
}

// runCompactionCascade executes the ordered compaction tiers:
//  1. Tier 1 (when HandoffModel is configured): BuildCompactionPrompt ->
//     LLM Generate (bounded by HandoffTimeout) -> EnsureConfirmedDecisions ->
//     VerifyIdentifierFidelity check.
//  2. Tier 2 (deterministic fallback / default): c.config.Summarizer
//     (DefaultScientificSummarizer).
func (c *Compactor) runCompactionCascade(
	ctx context.Context,
	old []*schema.Message,
	recent []*schema.Message,
	anchored []Invariant,
	decisions []ConfirmedDecision,
) (summary string, tierUsed string, fallbackReason string, err error) {
	if c.config.HandoffModel != nil {
		cand, reason := c.tryLLMHandoff(ctx, old, recent, anchored, decisions)
		if reason == "" && cand != "" {
			return cand, "handoff_llm", "", nil
		}
		fallbackReason = reason
	}
	summarizer := c.config.Summarizer
	if summarizer == nil {
		summarizer = DefaultScientificSummarizer
	}
	summary, err = summarizer(ctx, old)
	if err != nil {
		return "", "", fallbackReason, err
	}
	if focus := strings.TrimSpace(c.config.Focus); focus != "" && summary != "" && !strings.Contains(summary, focus) {
		summary = fmt.Sprintf("Focus: %s\n%s", focus, summary)
	}
	if c.config.HandoffModel != nil {
		return summary, "deterministic_fallback", fallbackReason, nil
	}
	return summary, "deterministic", "", nil
}

func (c *Compactor) tryLLMHandoff(
	ctx context.Context,
	old []*schema.Message,
	recent []*schema.Message,
	anchored []Invariant,
	decisions []ConfirmedDecision,
) (summary string, fallbackReason string) {
	timeout := c.config.HandoffTimeout
	if timeout <= 0 {
		timeout = defaultHandoffTimeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	handoffPrompt := BuildCompactionPrompt(old, anchored, decisions)
	if focus := strings.TrimSpace(c.config.Focus); focus != "" {
		handoffPrompt += "\nAdditional user focus directive (preserve full detail on this topic): " + focus + "\n"
	}
	var transcript strings.Builder
	if decBlock := FormatConfirmedDecisionsBlock(decisions); decBlock != "" {
		transcript.WriteString(decBlock)
		transcript.WriteString("\n\n")
	}
	for i, m := range old {
		if m == nil {
			continue
		}
		role := string(m.Role)
		if m.ToolName != "" {
			role += "(" + m.ToolName + ")"
		}
		txt := strings.TrimSpace(m.Content)
		if txt == "" {
			continue
		}
		if len(txt) > 2048 {
			txt = truncateUTF8Prefix(txt, 2048) + "...[truncated]"
		}
		fmt.Fprintf(&transcript, "[%d %s]: %s\n", i, role, txt)
	}
	input := []*schema.Message{
		schema.SystemMessage(handoffPrompt),
		schema.UserMessage("Session transcript to compact:\n" + transcript.String() + "\nProduce the 4-section scientific handoff summary now."),
	}
	reply, err := c.config.HandoffModel.Generate(tctx, input)
	if err != nil {
		if tctx.Err() == context.DeadlineExceeded {
			return "", "handoff_timeout"
		}
		return "", "handoff_error: " + err.Error()
	}
	if reply == nil || strings.TrimSpace(reply.Content) == "" {
		return "", "empty_handoff_output"
	}
	cand := EnsureConfirmedDecisions(strings.TrimSpace(reply.Content), decisions)
	// Verify scientific identifier fidelity across summary + kept recent turns
	// before accepting the LLM handoff; if any verbatim identifier was dropped,
	// fall back to deterministic summarization.
	checkMsgs := make([]*schema.Message, 0, len(recent)+1)
	checkMsgs = append(checkMsgs, schema.SystemMessage(cand))
	checkMsgs = append(checkMsgs, recent...)
	if rep := VerifyIdentifierFidelity(anchored, checkMsgs); !rep.Passed {
		return "", fmt.Sprintf("identifier_fidelity_failed: %d missing", len(rep.Missing))
	}
	return cand, ""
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
			line = truncateUTF8Prefix(line, 117) + "..."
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

// BuildCompactionPrompt builds Alma's structured 4-section scientific compaction
// prompt (## Active Work, ## Confirmed Decisions (User), ## Constraints, ## Context),
// injecting all persisted <confirmed-decisions> verbatim ahead of the transcript.
func BuildCompactionPrompt(old []*schema.Message, pinned []Invariant, decisions []ConfirmedDecision) string {
	allDecisions := collectConfirmedDecisions(decisions, pinned)
	var b strings.Builder
	b.WriteString("Summarize the compacted scientific session into EXACTLY 4 concise markdown sections in this order:\n")
	b.WriteString("1. ## Active Work (current experiment goal, active document URI/hash, open block/draft IDs, immediate next action; ## Active work)\n")
	b.WriteString("2. ## Confirmed Decisions (User) (copy EVERY user-confirmed parameter and ask_user answer verbatim — never paraphrase, drop, or alter; include rejected approaches prefixed with '✗ 勿重试' under ## Decisions)\n")
	b.WriteString("3. ## Constraints (user constraints, sample counts, concentrations/units, ModeLab/safety rules)\n")
	b.WriteString("4. ## Context (key literature/reagent identifiers: DOI, PMID, Cat#, BlockIDs — preserve verbatim)\n")
	if decBlock := FormatConfirmedDecisionsBlock(allDecisions); decBlock != "" {
		b.WriteString("\nPersisted user decisions (MUST appear verbatim under ## Confirmed Decisions (User)):\n")
		b.WriteString(decBlock)
		b.WriteByte('\n')
	}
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

// BuildScientificHandoffPrompt builds the 4-section scientific handoff prompt
// for LLM-assisted compaction (backward-compatible wrapper over BuildCompactionPrompt).
func BuildScientificHandoffPrompt(old []*schema.Message, pinned []Invariant) string {
	return BuildCompactionPrompt(old, pinned, nil)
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

// MaxToolLineBytes caps any single line inside a reduced tool excerpt so
// minified JSON or giant CSV rows cannot blow out a single-line spill preview.
const MaxToolLineBytes = 512

// ToolReduceMeta captures exact byte/line recovery metadata for ReduceToolResultWithMeta.
type ToolReduceMeta struct {
	Reduced      string
	Spilled      bool
	Handle       string
	TotalBytes   int
	TotalLines   int
	HeadLines    int
	TailLines    int
	ElidedLines  int
	ElidedBytes  int
	CappedLines  int
	RecoveryHint string
}

func isHelpSpillExempt(toolName, content string) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(toolName)), "help://") {
		return true
	}
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "[help://") {
		return true
	}
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, "help://") {
		var probe struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal([]byte(trimmed), &probe) == nil &&
			strings.HasPrefix(strings.ToLower(strings.TrimSpace(probe.URI)), "help://") {
			return true
		}
	}
	return false
}

// truncateUTF8Prefix truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func truncateUTF8Prefix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// truncateUTF8Suffix returns the last at most maxBytes of s on a valid UTF-8 rune boundary.
func truncateUTF8Suffix(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func capToolLine(line string, capBytes int) (string, bool) {
	if capBytes <= 0 || len(line) <= capBytes {
		return line, false
	}
	extra := len(line) - capBytes
	suffix := fmt.Sprintf("... [+%d B]", extra)
	if len(suffix) >= capBytes {
		return truncateUTF8Prefix(line, capBytes), true
	}
	keep := capBytes - len(suffix)
	// Recompute exact omitted bytes after reserving suffix room.
	prefix := truncateUTF8Prefix(line, keep)
	omitted := len(line) - len(prefix)
	suffix = fmt.Sprintf("... [+%d B]", omitted)
	if len(prefix)+len(suffix) > capBytes {
		prefix = truncateUTF8Prefix(line, capBytes-len(suffix))
	}
	return prefix + suffix, true
}

// ReduceToolResult spills oversized content and returns a bounded head+tail
// excerpt with 512 B per-line column cap and exact byte/line recovery metadata.
// Progressive-disclosure help:// payloads are strictly exempt and returned verbatim.
func ReduceToolResult(toolName, content string, maxBytes int, spillFn func(string) (string, error)) (reduced string, spilled bool, err error) {
	meta, err := ReduceToolResultWithMeta(toolName, content, maxBytes, spillFn)
	if err != nil {
		return "", false, err
	}
	return meta.Reduced, meta.Spilled, nil
}

// ReduceToolResultWithMeta performs head+tail middle elision with a 512 B/line
// column cap, exempts help:// content, and returns structured recovery metadata.
func ReduceToolResultWithMeta(toolName, content string, maxBytes int, spillFn func(string) (string, error)) (*ToolReduceMeta, error) {
	totalLines := strings.Count(content, "\n") + 1
	meta := &ToolReduceMeta{
		Reduced:    content,
		TotalBytes: len(content),
		TotalLines: totalLines,
	}
	if isHelpSpillExempt(toolName, content) || maxBytes < 0 || len(content) <= maxBytes {
		return meta, nil
	}
	if spillFn == nil {
		return nil, fmt.Errorf("spill function is required for oversized %s result", toolName)
	}
	handle, err := spillFn(content)
	if err != nil {
		return nil, err
	}
	meta.Spilled = true
	meta.Handle = handle

	notice := fmt.Sprintf("[%s result spilled to %s (%d bytes, %d lines)]\n", toolName, handle, len(content), totalLines)
	if len(notice) >= maxBytes {
		meta.Reduced = truncateUTF8Prefix(notice, maxBytes)
		meta.ElidedLines = totalLines
		meta.ElidedBytes = len(content)
		meta.RecoveryHint = fmt.Sprintf("read(%q)", handle)
		return meta, nil
	}

	remaining := maxBytes - len(notice)
	lines := strings.Split(content, "\n")

	// Single-line or 2-line giant payload (e.g. minified JSON): head+tail slice
	// capped so no displayed line exceeds MaxToolLineBytes and total <= maxBytes.
	if len(lines) < 3 {
		marker := fmt.Sprintf("\n... [elided %%d bytes; read(%q) for full output] ...\n", handle)
		shortMarker := "...[elided]..."
		maxLineSlice := MaxToolLineBytes / 2
		// Check if full marker fits with at least 16 bytes of head+tail content.
		testMarker := fmt.Sprintf(marker, len(content))
		useMarker := testMarker
		if len(useMarker)+16 > remaining {
			useMarker = shortMarker
		}
		if len(useMarker) >= remaining {
			sliceBudget := remaining
			if sliceBudget > MaxToolLineBytes {
				sliceBudget = MaxToolLineBytes
			}
			head := truncateUTF8Prefix(content, sliceBudget)
			meta.HeadLines = 1
			meta.ElidedBytes = len(content) - len(head)
			if len(content) > MaxToolLineBytes {
				meta.CappedLines = 1
			}
			meta.RecoveryHint = fmt.Sprintf("read(%q)", handle)
			meta.Reduced = notice + head
			return meta, nil
		}
		avail := remaining - len(useMarker)
		headLen := (avail + 1) / 2
		tailLen := avail - headLen
		if headLen > maxLineSlice {
			headLen = maxLineSlice
		}
		if tailLen > maxLineSlice {
			tailLen = maxLineSlice
		}
		head := truncateUTF8Prefix(content, headLen)
		tail := truncateUTF8Suffix(content, tailLen)
		elidedBytes := len(content) - len(head) - len(tail)
		if elidedBytes < 0 {
			elidedBytes = 0
		}
		finalMarker := useMarker
		if useMarker == testMarker {
			finalMarker = fmt.Sprintf(marker, elidedBytes)
		}
		combined := notice + head + finalMarker + tail
		if len(combined) > maxBytes {
			// Re-trim tail slightly if digit count changed marker length.
			excess := len(combined) - maxBytes
			if len(tail) > excess {
				tail = truncateUTF8Suffix(tail, len(tail)-excess)
			} else {
				tail = ""
			}
			combined = notice + head + finalMarker + tail
			if len(combined) > maxBytes {
				combined = truncateUTF8Prefix(combined, maxBytes)
			}
		}
		meta.HeadLines = 1
		meta.TailLines = 1
		meta.ElidedBytes = elidedBytes
		if len(lines[0]) > MaxToolLineBytes || (len(lines) == 2 && len(lines[1]) > MaxToolLineBytes) {
			meta.CappedLines = len(lines)
		}
		meta.RecoveryHint = fmt.Sprintf("read(%q)", handle)
		meta.Reduced = combined
		return meta, nil
	}

	// Multi-line head+tail middle elision with 512 B per-line column cap.
	// Reserve budget for the middle elision marker with exact line-range recovery hint.
	sampleHint := fmt.Sprintf("%s#lines=%d-%d", handle, totalLines, totalLines)
	sampleMarker := fmt.Sprintf("\n... [%d lines / %d bytes elided; recover via read(%q)] ...\n", totalLines, len(content), sampleHint)
	compactMarker := "\n... [elided] ...\n"
	markerReserve := len(sampleMarker)
	useCompactMarker := false
	if markerReserve+32 > remaining {
		markerReserve = len(compactMarker)
		useCompactMarker = true
	}
	if markerReserve >= remaining {
		meta.Reduced = truncateUTF8Prefix(notice+content, maxBytes)
		meta.RecoveryHint = fmt.Sprintf("read(%q)", handle)
		return meta, nil
	}

	excerptBudget := remaining - markerReserve
	headBudget := (excerptBudget * 55) / 100
	tailBudget := excerptBudget - headBudget

	var headOut []string
	headUsed := 0
	capped := 0
	for i := 0; i < len(lines); i++ {
		cl, wasCap := capToolLine(lines[i], MaxToolLineBytes)
		add := len(cl)
		if len(headOut) > 0 {
			add++ // '\n'
		}
		if headUsed+add > headBudget {
			if len(headOut) == 0 && headBudget > 0 {
				cl = truncateUTF8Prefix(cl, headBudget)
				headOut = append(headOut, cl)
				headUsed += len(cl)
				if wasCap || len(cl) < len(lines[i]) {
					capped++
				}
			}
			break
		}
		headOut = append(headOut, cl)
		headUsed += add
		if wasCap {
			capped++
		}
	}

	var tailRev []string
	tailUsed := 0
	minTailIdx := len(headOut)
	for i := len(lines) - 1; i >= minTailIdx; i-- {
		cl, wasCap := capToolLine(lines[i], MaxToolLineBytes)
		add := len(cl)
		if len(tailRev) > 0 {
			add++ // '\n'
		}
		if tailUsed+add > tailBudget {
			if len(tailRev) == 0 && tailBudget > 0 {
				cl = truncateUTF8Prefix(cl, tailBudget)
				tailRev = append(tailRev, cl)
				tailUsed += len(cl)
				if wasCap || len(cl) < len(lines[i]) {
					capped++
				}
			}
			break
		}
		tailRev = append(tailRev, cl)
		tailUsed += add
		if wasCap {
			capped++
		}
	}

	// Reverse tailRev into chronological order.
	for i, j := 0, len(tailRev)-1; i < j; i, j = i+1, j-1 {
		tailRev[i], tailRev[j] = tailRev[j], tailRev[i]
	}

	headCount := len(headOut)
	tailCount := len(tailRev)
	elidedLines := totalLines - headCount - tailCount
	if elidedLines < 0 {
		elidedLines = 0
	}
	elidedBytes := 0
	for i := headCount; i < len(lines)-tailCount; i++ {
		elidedBytes += len(lines[i]) + 1
	}

	firstElidedLine := headCount + 1
	lastElidedLine := totalLines - tailCount
	recoveryHint := fmt.Sprintf("%s#lines=%d-%d", handle, firstElidedLine, lastElidedLine)
	if elidedLines == 0 {
		recoveryHint = handle
	}

	headText := strings.Join(headOut, "\n")
	tailText := strings.Join(tailRev, "\n")
	var midMarker string
	if useCompactMarker {
		midMarker = compactMarker
	} else {
		midMarker = fmt.Sprintf("\n... [%d lines / %d bytes elided; recover via read(%q)] ...\n", elidedLines, elidedBytes, recoveryHint)
	}

	out := notice + headText + midMarker + tailText
	if len(out) > maxBytes {
		out = truncateUTF8Prefix(out, maxBytes)
	}

	meta.Reduced = out
	meta.HeadLines = headCount
	meta.TailLines = tailCount
	meta.ElidedLines = elidedLines
	meta.ElidedBytes = elidedBytes
	meta.CappedLines = capped
	meta.RecoveryHint = recoveryHint
	return meta, nil
}
